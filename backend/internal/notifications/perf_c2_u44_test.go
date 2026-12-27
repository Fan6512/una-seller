package notifications

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// U4.4 is an isolated, test-only combination of the U4.2 bounded wait,
// the U4.3 server-side termination arm and an independent per-attempt
// credential. It is never wired into the production receiver: the real
// eight slots, 400ms ACK deadline and pool configuration are unchanged.
const (
	perfC2U44AttemptLockClass = 131001
	perfC2U44Epoch            = 1
)

// The credential is written in the same transaction as the receipt/job and
// is bound to the attempt, the full receipt identity and the fixture epoch.
// A credential for another attempt, scope or epoch can never match.
const perfC2U44CredentialSQL = `INSERT INTO public.perf_c2_u44_attempt
	(attempt,store_id,owner_id,parent_id,app_id,user_id,topic,resource_id,event_key,epoch,outcome)
	SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11
	WHERE EXISTS (SELECT 1 FROM app.meli_notification_inbox
		WHERE store_id=$2::text::uuid AND owner_user_id=$3::text::uuid AND parent_seller_id=$4
		AND application_id=$5 AND notification_user_id=$6 AND topic=$7 AND resource_id=$8 AND event_key=$9)`

const perfC2U44CredentialTable = `CREATE TABLE public.perf_c2_u44_attempt (
	attempt int PRIMARY KEY,
	store_id text NOT NULL,
	owner_id text NOT NULL,
	parent_id text NOT NULL,
	app_id text NOT NULL,
	user_id text NOT NULL,
	topic text NOT NULL,
	resource_id text NOT NULL,
	event_key text NOT NULL,
	epoch int NOT NULL,
	outcome text NOT NULL CHECK (outcome IN ('accepted_new','accepted_duplicate')))`

type perfC2U44ScopeKey struct {
	user, topic, resource, key string
}

func perfC2U44Key(k perfIdentity) perfC2U44ScopeKey {
	return perfC2U44ScopeKey{k.user, k.topic, k.resource, k.key}
}

func perfC2U44SingleScope(k perfIdentity) func(Event) (perfIdentity, bool) {
	return func(e Event) (perfIdentity, bool) {
		if e.Key == k.key && e.ResourceID == k.resource && e.ApplicationID == k.app &&
			e.Topic == k.topic && e.UserID == k.user {
			return k, true
		}
		return perfIdentity{}, false
	}
}

func perfC2U44MapScope(m map[perfC2U44ScopeKey]perfIdentity) func(Event) (perfIdentity, bool) {
	return func(e Event) (perfIdentity, bool) {
		k, ok := m[perfC2U44Key(perfIdentity{user: e.UserID, topic: e.Topic, resource: e.ResourceID, key: e.Key})]
		if !ok || e.ApplicationID != k.app {
			return perfIdentity{}, false
		}
		return k, true
	}
}

type perfC2U44AttemptRecord struct {
	Attempt           int32
	Identity          perfIdentity
	Epoch             int
	Kind              string
	Outcome           string
	CredentialOutcome string
	CredentialWritten bool
}

type perfC2U44RequestTiming struct {
	GateWait, Acquire, Admission, ReceiptSQL, Credential, Commit time.Duration
	Attempts                                                     int
}

type perfC2U44AttemptTiming struct {
	Acquire, Admission, ReceiptSQL, Credential, Commit time.Duration
}

type perfC2U44CombinedSink struct {
	p             PostgresInbox
	gate          chan struct{}
	epoch         int
	serverTimeout bool
	resolve       func(Event) (perfIdentity, bool)

	waiting, peakWaiting    atomic.Int64
	active, peakActive      atomic.Int64
	probes, busyProbes      atomic.Int64
	busyRollbacks           atomic.Int64
	budgetRollbacks         atomic.Int64
	precommitRejections     atomic.Int64
	commitStarted, commitOK atomic.Int64
	commitErrors            atomic.Int64
	serverTerminations      atomic.Int64
	statementTerminations   atomic.Int64
	lockTerminations        atomic.Int64
	serverRollbacks         atomic.Int64
	clientDeadlineDuringSQL atomic.Int64
	unconfirmedRollbacks    atomic.Int64
	credentialInserted      atomic.Int64
	credentialFailures      atomic.Int64
	minCommitBudgetNS       atomic.Int64
	nextAttempt             atomic.Int32

	issued, acquireFailed, acquiredNoBegin, beginFailed, begun atomic.Int64

	mu      sync.Mutex
	ledger  []perfC2U44AttemptRecord
	timings []perfC2U44RequestTiming
}

func newPerfC2U44CombinedSink(p PostgresInbox, resolve func(Event) (perfIdentity, bool), serverTimeout bool, startAttempt int32) *perfC2U44CombinedSink {
	s := &perfC2U44CombinedSink{
		p:             p,
		gate:          make(chan struct{}, 1),
		epoch:         perfC2U44Epoch,
		serverTimeout: serverTimeout,
		resolve:       resolve,
	}
	s.nextAttempt.Store(startAttempt)
	return s
}

func (s *perfC2U44CombinedSink) Enqueue(ctx context.Context, e Event) error {
	err := perfTrackEnqueue(ctx, e, s.enqueue)
	if errors.Is(err, errC2PrecommitBudget) {
		s.precommitRejections.Add(1)
		if w, ok := ctx.Value(perfReasonKey{}).(*perfReasonWriter); ok {
			w.reason = "precommit_budget"
		}
	}
	return err
}

func (s *perfC2U44CombinedSink) enqueue(ctx context.Context, e Event) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("U4.4 requires the original receiver deadline")
	}
	scope, ok := s.resolve(e)
	if !ok {
		return ErrScope
	}
	cutoff := deadline.Add(-perfC2CommitReserve)
	prep, cancel := context.WithDeadline(ctx, cutoff)
	defer cancel()

	// Waiting consumes an existing receiver slot, but no database connection.
	// No queue of HTTP requests is introduced outside the eight slots.
	var timing perfC2U44RequestTiming
	gateStart := time.Now()
	perfC2Max(&s.peakWaiting, s.waiting.Add(1))
	select {
	case s.gate <- struct{}{}:
		s.waiting.Add(-1)
		timing.GateWait = time.Since(gateStart)
	case <-prep.Done():
		s.waiting.Add(-1)
		timing.GateWait = time.Since(gateStart)
		s.recordTiming(timing)
		return errC2PrecommitBudget
	}
	defer func() { <-s.gate }()
	beginBefore := cutoff
	for {
		if prep.Err() != nil || !time.Now().Before(beginBefore) {
			s.recordTiming(timing)
			return errC2PrecommitBudget
		}
		retry, err, at := s.attempt(ctx, prep, cutoff, beginBefore, e, scope)
		timing.Acquire += at.Acquire
		timing.Admission += at.Admission
		timing.ReceiptSQL += at.ReceiptSQL
		timing.Credential += at.Credential
		timing.Commit += at.Commit
		timing.Attempts++
		if !retry {
			s.recordTiming(timing)
			return err
		}
		// A busy probe has explicitly rolled back and returned its connection.
		// Match U4.2: no new BEGIN in the final partial probe interval.
		beginBefore = cutoff.Add(-perfC2ProbeBackoff)
		// This bounded backoff never holds a transaction or a pool connection.
		timer := time.NewTimer(perfC2ProbeBackoff)
		select {
		case <-prep.Done():
			timer.Stop()
			s.recordTiming(timing)
			return errC2PrecommitBudget
		case <-timer.C:
		}
	}
}

func (s *perfC2U44CombinedSink) recordUnconfirmedRollback(attemptID int32, scope perfIdentity, outcome string) {
	s.unconfirmedRollbacks.Add(1)
	s.record(perfC2U44AttemptRecord{
		Attempt: attemptID, Identity: scope, Epoch: s.epoch,
		Kind: "rollback_unconfirmed_unknown", Outcome: outcome, CredentialOutcome: outcome,
	})
}

func (s *perfC2U44CombinedSink) attempt(ctx, prep context.Context, cutoff, beginBefore time.Time, e Event, scope perfIdentity) (bool, error, perfC2U44AttemptTiming) {
	var timing perfC2U44AttemptTiming
	attemptID := s.nextAttempt.Add(1)
	s.issued.Add(1)
	acquireStart := time.Now()
	conn, err := s.p.DB.Acquire(prep)
	timing.Acquire = time.Since(acquireStart)
	if err != nil {
		s.acquireFailed.Add(1)
		s.record(perfC2U44AttemptRecord{Attempt: attemptID, Identity: scope, Epoch: s.epoch, Kind: "acquire_no_connection"})
		if prep.Err() != nil {
			return false, errC2PrecommitBudget, timing // No connection, no write.
		}
		return false, err, timing
	}
	perfC2Max(&s.peakActive, s.active.Add(1))
	defer s.active.Add(-1)
	defer conn.Release()
	// Checkout is not a dispatched BEGIN. Account for this attempt separately
	// from failed checkout and from an invoked but unconfirmed BEGIN.
	if prep.Err() != nil || !time.Now().Before(beginBefore) {
		s.acquiredNoBegin.Add(1)
		s.record(perfC2U44AttemptRecord{Attempt: attemptID, Identity: scope, Epoch: s.epoch, Kind: "acquired_no_begin"})
		return false, errC2PrecommitBudget, timing
	}
	tx, err := conn.Begin(prep)
	if err != nil {
		s.beginFailed.Add(1)
		s.record(perfC2U44AttemptRecord{Attempt: attemptID, Identity: scope, Epoch: s.epoch, Kind: "begin_unconfirmed_unknown"})
		return false, err, timing
	}
	s.begun.Add(1)
	terminal := false
	credentialWritten := false
	fallbackOutcome := ""
	finish := func(kind, outcome string) {
		if terminal {
			panic("duplicate U4.4 attempt terminal record")
		}
		terminal = true
		s.record(perfC2U44AttemptRecord{
			Attempt: attemptID, Identity: scope, Epoch: s.epoch,
			Kind: kind, Outcome: outcome, CredentialOutcome: outcome,
			CredentialWritten: credentialWritten,
		})
	}
	unconfirmed := func(outcome string) {
		s.unconfirmedRollbacks.Add(1)
		finish("rollback_unconfirmed_unknown", outcome)
	}
	// Every transaction with a returned handle has exactly one terminal
	// record. Unexpected early errors keep their original HTTP outcome;
	// affirmative rollback is evidence, not a new HTTP classification.
	defer func() {
		if terminal {
			return
		}
		if err := tx.Rollback(ctx); err != nil {
			unconfirmed(fallbackOutcome)
			return
		}
		finish("error_rollback_confirmed", fallbackOutcome)
	}()
	defer func() {
		if terminal {
			_ = tx.Rollback(ctx)
		}
	}()
	rejectBudget := func(outcome string) (bool, error, perfC2U44AttemptTiming) {
		if err := tx.Rollback(ctx); err != nil {
			unconfirmed(outcome)
			return false, fmt.Errorf("U4.4 precommit rollback not confirmed: %w", err), timing
		}
		s.budgetRollbacks.Add(1)
		finish("precommit_budget_rollback", outcome)
		return false, errC2PrecommitBudget, timing
	}
	// Per-attempt guard (Rank 1) is taken before the legacy global admission
	// guard. The attempt id is unique, so this cannot contend with or invert
	// the order of the existing admission lock.
	if _, err := tx.Exec(prep, `SELECT pg_advisory_xact_lock($1,$2::int)`, int32(perfC2U44AttemptLockClass), attemptID); err != nil {
		if prep.Err() != nil {
			return rejectBudget("")
		}
		return false, err, timing
	}
	s.probes.Add(1)
	admissionStart := time.Now()
	var synchronous string
	var acquired bool
	err = tx.QueryRow(prep, `SELECT set_config('synchronous_commit','on',true),
		pg_try_advisory_xact_lock($1)`, pgx.QueryExecModeExec, int64(queueAdmissionLock)).Scan(&synchronous, &acquired)
	timing.Admission = time.Since(admissionStart)
	if err != nil {
		if prep.Err() != nil {
			return rejectBudget("")
		}
		return false, err, timing
	}
	if synchronous != "on" {
		return false, errors.New("U4.4 synchronous commit not established"), timing
	}
	if !acquired {
		if err := tx.Rollback(ctx); err != nil {
			unconfirmed("")
			return false, err, timing
		}
		s.busyProbes.Add(1)
		s.busyRollbacks.Add(1)
		finish("busy_rollback", "")
		return true, nil, timing
	}
	if prep.Err() != nil || !time.Now().Before(cutoff) {
		return rejectBudget("")
	}
	if s.serverTimeout {
		// Leave 50ms before the existing preparation cutoff for a server
		// error to reach the client. This does not reset the outer deadline.
		remaining := time.Until(cutoff) - 50*time.Millisecond
		if remaining < time.Millisecond {
			return rejectBudget("")
		}
		lock := min(remaining, 150*time.Millisecond)
		if _, err := tx.Exec(prep, `SELECT set_config('statement_timeout',$1,true),
			set_config('lock_timeout',$2,true)`,
			pgx.QueryExecModeExec, fmt.Sprint(remaining.Milliseconds())+"ms", fmt.Sprint(lock.Milliseconds())+"ms"); err != nil {
			return false, err, timing
		}
	}
	receiptStart := time.Now()
	outcome, err := enqueueReceiptOutcome(prep, tx, e, "webhook", webhookReceiptSQL, pgx.QueryExecModeExec)
	timing.ReceiptSQL = time.Since(receiptStart)
	if err != nil {
		var pgErr *pgconn.PgError
		if s.serverTimeout && errors.As(err, &pgErr) && (pgErr.Code == "57014" || pgErr.Code == "55P03") {
			// Require server error, still-live request context, and affirmative
			// ROLLBACK. Missing evidence remains persistence_unresolved.
			s.serverTerminations.Add(1)
			if pgErr.Code == "57014" {
				s.statementTerminations.Add(1)
			} else {
				s.lockTerminations.Add(1)
			}
			if ctx.Err() != nil {
				s.clientDeadlineDuringSQL.Add(1)
				finish("server_error_client_deadline_unknown", "")
				return false, err, timing
			}
			if rollbackErr := tx.Rollback(ctx); rollbackErr != nil {
				unconfirmed("")
				return false, fmt.Errorf("U4.4 rollback unconfirmed: %w", rollbackErr), timing
			}
			s.serverRollbacks.Add(1)
			finish("server_timeout_rollback", "")
			return false, errC2PrecommitBudget, timing
		}
		if prep.Err() != nil {
			return rejectBudget("")
		}
		return false, err, timing
	}
	// The independent attempt credential is written in the same transaction
	// as the receipt/job. A rollback therefore leaves no partial credential.
	fallbackOutcome = string(outcome)
	credentialStart := time.Now()
	tag, err := tx.Exec(prep, perfC2U44CredentialSQL,
		attemptID, scope.store, scope.owner, scope.parent, scope.app, scope.user,
		scope.topic, scope.resource, scope.key, s.epoch, string(outcome))
	timing.Credential = time.Since(credentialStart)
	if err != nil {
		if prep.Err() != nil {
			return rejectBudget("")
		}
		return false, err, timing
	}
	if tag.RowsAffected() != 1 {
		s.credentialFailures.Add(1)
		return false, errors.New("U4.4 credential scope mismatch"), timing
	}
	credentialWritten = true
	s.credentialInserted.Add(1)
	// Receipt SQL, credential and guard acquisition must fit before the
	// cutoff. No fresh timeout is created for COMMIT.
	remaining := time.Until(cutoff.Add(perfC2CommitReserve))
	if prep.Err() != nil || remaining < perfC2CommitReserve {
		return rejectBudget(string(outcome))
	}
	if s.serverTimeout {
		// Transaction-local statement timeout otherwise also applies to
		// COMMIT. Remove it before rechecking the original reserve.
		if _, err := tx.Exec(prep, "SELECT set_config('statement_timeout','0',true), set_config('lock_timeout','0',true)", pgx.QueryExecModeExec); err != nil {
			return false, err, timing
		}
		remaining = time.Until(cutoff.Add(perfC2CommitReserve))
		if prep.Err() != nil || remaining < perfC2CommitReserve {
			return rejectBudget(string(outcome))
		}
	}
	for old := s.minCommitBudgetNS.Load(); (old == 0 || remaining.Nanoseconds() < old) &&
		!s.minCommitBudgetNS.CompareAndSwap(old, remaining.Nanoseconds()); old = s.minCommitBudgetNS.Load() {
	}
	commitStart := time.Now()
	s.commitStarted.Add(1)
	err = tx.Commit(ctx)
	timing.Commit = time.Since(commitStart)
	if err != nil {
		// Any COMMIT error remains UNKNOWN; the credential readback never
		// rewrites the original classification.
		s.commitErrors.Add(1)
		finish("commit_unknown", string(outcome))
		return false, err, timing
	}
	s.commitOK.Add(1)
	finish("committed", string(outcome))
	return false, nil, timing
}

func (s *perfC2U44CombinedSink) record(rec perfC2U44AttemptRecord) {
	s.mu.Lock()
	s.ledger = append(s.ledger, rec)
	s.mu.Unlock()
}

func (s *perfC2U44CombinedSink) recordTiming(t perfC2U44RequestTiming) {
	s.mu.Lock()
	s.timings = append(s.timings, t)
	s.mu.Unlock()
}

func (s *perfC2U44CombinedSink) snapshotLedger() []perfC2U44AttemptRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]perfC2U44AttemptRecord(nil), s.ledger...)
}

func (s *perfC2U44CombinedSink) snapshotTimings() []perfC2U44RequestTiming {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]perfC2U44RequestTiming(nil), s.timings...)
}

func (s *perfC2U44CombinedSink) assertEvidence(t *testing.T, name string) {
	t.Helper()
	if s.active.Load() != 0 || s.waiting.Load() != 0 || len(s.gate) != 0 ||
		s.peakActive.Load() > 1 || s.peakWaiting.Load() > 8 {
		t.Fatalf("U4.4 candidate exceeded or leaked its local gate/connection budget: active=%d waiting=%d gate=%d peak_active=%d peak_waiting=%d",
			s.active.Load(), s.waiting.Load(), len(s.gate), s.peakActive.Load(), s.peakWaiting.Load())
	}
	if s.credentialFailures.Load() != 0 {
		t.Fatalf("U4.4 credential binding failed: %d", s.credentialFailures.Load())
	}
	if s.busyRollbacks.Load() != s.busyProbes.Load() {
		t.Fatalf("U4.4 busy probe rollback evidence mismatch: probes=%d rollbacks=%d", s.busyProbes.Load(), s.busyRollbacks.Load())
	}
	ledger := s.snapshotLedger()
	seen := make(map[int32]bool, len(ledger))
	var acquiredFailed, acquiredNoBegin, beginFailed, begun, committed, commitUnknown, credentialWritten int64
	for _, rec := range ledger {
		if seen[rec.Attempt] {
			t.Fatalf("duplicate attempt terminal: %d", rec.Attempt)
		}
		seen[rec.Attempt] = true
		switch rec.Kind {
		case "acquire_no_connection":
			acquiredFailed++
		case "acquired_no_begin":
			acquiredNoBegin++
			if rec.CredentialWritten || rec.Outcome != "" || rec.CredentialOutcome != "" {
				t.Fatal("attempt without BEGIN recorded a credential or outcome")
			}
		case "begin_unconfirmed_unknown":
			beginFailed++
		case "committed":
			begun++
			committed++
		case "commit_unknown":
			begun++
			commitUnknown++
		case "busy_rollback", "precommit_budget_rollback", "server_timeout_rollback",
			"error_rollback_confirmed", "rollback_unconfirmed_unknown", "server_error_client_deadline_unknown":
			begun++
		default:
			t.Fatalf("unknown attempt terminal: %q", rec.Kind)
		}
		if rec.CredentialWritten {
			credentialWritten++
		}
	}
	if int64(len(ledger)) != s.issued.Load() || acquiredFailed != s.acquireFailed.Load() ||
		acquiredNoBegin != s.acquiredNoBegin.Load() || beginFailed != s.beginFailed.Load() || begun != s.begun.Load() ||
		acquiredFailed+acquiredNoBegin+beginFailed+begun != s.issued.Load() ||
		committed != s.commitOK.Load() || commitUnknown != s.commitErrors.Load() ||
		committed+commitUnknown != s.commitStarted.Load() || credentialWritten != s.credentialInserted.Load() {
		t.Fatalf("attempt ledger conservation: issued=%d rows=%d acquire_failed=%d acquired_no_begin=%d begin_failed=%d begun=%d committed=%d commit_unknown=%d credential_written=%d",
			s.issued.Load(), len(ledger), acquiredFailed, acquiredNoBegin, beginFailed, begun, committed, commitUnknown, credentialWritten)
	}
	t.Logf("C2 P1 attempt conservation issued=%d acquire_failed=%d acquired_no_begin=%d begin_failed=%d begun=%d committed=%d commit_unknown=%d credential_written=%d",
		s.issued.Load(), acquiredFailed, acquiredNoBegin, beginFailed, begun, committed, commitUnknown, credentialWritten)
	minBudget := time.Duration(s.minCommitBudgetNS.Load())
	if s.commitStarted.Load() > 0 && minBudget < perfC2CommitReserve {
		t.Fatalf("U4.4 commit reserve violated: %s", minBudget)
	}
	t.Logf("C2 U44 combined case=%s peak_waiters=%d peak_active=%d probes=%d busy=%d busy_rollbacks=%d precommit_reject=%d budget_rollbacks=%d commit_started=%d commit_ok=%d commit_err=%d server_term=%d stmt_term=%d lock_term=%d server_rollbacks=%d client_deadline_sql=%d credentials=%d unconfirmed_rollbacks=%d min_budget=%s reserve=%s",
		name, s.peakWaiting.Load(), s.peakActive.Load(), s.probes.Load(), s.busyProbes.Load(), s.busyRollbacks.Load(),
		s.precommitRejections.Load(), s.budgetRollbacks.Load(), s.commitStarted.Load(), s.commitOK.Load(), s.commitErrors.Load(),
		s.serverTerminations.Load(), s.statementTerminations.Load(), s.lockTerminations.Load(), s.serverRollbacks.Load(),
		s.clientDeadlineDuringSQL.Load(), s.credentialInserted.Load(), s.unconfirmedRollbacks.Load(), minBudget, perfC2CommitReserve)
}

// Independent verifier: a dedicated connection, separate from the measured
// pool. Each read fences the original attempt guard with a non-blocking
// try-lock and uses a fresh transaction/statement. A missing credential is
// reported as absent_unknown, never as proof of rollback.
type perfC2U44Verifier struct {
	conn *pgx.Conn
}

func newPerfC2U44Verifier(t *testing.T, ctx context.Context, p PostgresInbox) *perfC2U44Verifier {
	t.Helper()
	cfg := p.DB.Config().ConnConfig.Copy()
	cfg.Tracer = nil
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &perfC2U44Verifier{conn: conn}
}

func (v *perfC2U44Verifier) close(ctx context.Context) {
	_ = v.conn.Close(ctx)
}

func (v *perfC2U44Verifier) readAttempt(t *testing.T, ctx context.Context, attempt int32, k perfIdentity, epoch int) string {
	t.Helper()
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := v.conn.Begin(readCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(readCtx)
	var acquired bool
	if err := tx.QueryRow(readCtx, `SELECT pg_try_advisory_xact_lock($1,$2::int)`,
		int32(perfC2U44AttemptLockClass), attempt).Scan(&acquired); err != nil {
		t.Fatal(err)
	}
	if !acquired {
		return "inflight_unknown"
	}
	var outcome string
	err = tx.QueryRow(readCtx, `SELECT outcome FROM public.perf_c2_u44_attempt
		WHERE attempt=$1 AND store_id=$2 AND owner_id=$3 AND parent_id=$4 AND app_id=$5
		AND user_id=$6 AND topic=$7 AND resource_id=$8 AND event_key=$9 AND epoch=$10`,
		attempt, k.store, k.owner, k.parent, k.app, k.user, k.topic, k.resource, k.key, epoch).Scan(&outcome)
	if errors.Is(err, pgx.ErrNoRows) {
		return "absent_unknown"
	}
	if err != nil {
		t.Fatal(err)
	}
	return outcome
}

func perfC2U44ReadAttempt(t *testing.T, ctx context.Context, p PostgresInbox, attempt int32, k perfIdentity, epoch int) string {
	t.Helper()
	v := newPerfC2U44Verifier(t, ctx, p)
	defer v.close(context.Background())
	return v.readAttempt(t, ctx, attempt, k, epoch)
}

func perfC2U44AssertReceiptJob(t *testing.T, ctx context.Context, p PostgresInbox, k perfIdentity, want int) {
	t.Helper()
	assertCount(t, ctx, p, want, `SELECT count(*) FROM app.meli_notification_inbox
		WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4
		AND notification_user_id=$5 AND topic=$6 AND resource_id=$7 AND event_key=$8`,
		k.store, k.owner, k.parent, k.app, k.user, k.topic, k.resource, k.key)
	assertCount(t, ctx, p, want, `SELECT count(*) FROM app.meli_notification_jobs
		WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4
		AND topic=$5 AND resource_id=$6 AND generation=1`,
		k.store, k.owner, k.parent, k.app, k.topic, k.resource)
}

func perfC2U44CredentialRows(t *testing.T, ctx context.Context, p PostgresInbox, resource string) int {
	t.Helper()
	var n int
	if err := p.DB.QueryRow(ctx, "SELECT count(*) FROM public.perf_c2_u44_attempt WHERE resource_id=$1", resource).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// U4.4-A combined prototype: U4.2 bounded wait + U4.3 server termination +
// independent attempt credential, verified on the real isolated PG17 path.
func perfC2U44Combined(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	p = perfTracedPool(t, ctx, p)
	defer cleanStores(t, ctx, p)
	mustExec(t, ctx, p, perfC2U44CredentialTable)
	defer mustExec(t, ctx, p, "DROP TABLE public.perf_c2_u44_attempt")

	t.Run("begin_boundary", func(t *testing.T) { perfC2U44BeginBoundary(t, ctx, p) })

	// A failed ROLLBACK must retain a complete attempt record and remain
	// distinct from a confirmed rollback in downstream evidence classification.
	t.Run("unconfirmed_rollback_ledger", func(t *testing.T) {
		sink := newPerfC2U44CombinedSink(p, nil, true, 0)
		scope := perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, "49999499", "c2-u44-unconfirmed-rollback")
		sink.recordUnconfirmedRollback(77, scope, "")
		ledger := sink.snapshotLedger()
		if sink.unconfirmedRollbacks.Load() != 1 || len(ledger) != 1 {
			t.Fatalf("unconfirmed rollback accounting: count=%d ledger=%+v", sink.unconfirmedRollbacks.Load(), ledger)
		}
		rec := ledger[0]
		if rec.Attempt != 77 || rec.Identity != scope || rec.Epoch != perfC2U44Epoch ||
			rec.Kind != "rollback_unconfirmed_unknown" || rec.Outcome != "" || rec.CredentialOutcome != "" {
			t.Fatalf("incomplete unconfirmed rollback evidence: %+v", rec)
		}
		if class := perfC2U44CredentialEvidenceClass(rec.Kind, rec.CredentialOutcome, "absent_unknown"); class != "unknown_absent" {
			t.Fatalf("missing credential must remain UNKNOWN, got %q", class)
		}
		if class := perfC2U44CredentialEvidenceClass(rec.Kind, rec.CredentialOutcome, "inflight_unknown"); class != "unknown_inflight" {
			t.Fatalf("in-flight credential must remain UNKNOWN, got %q", class)
		}
	})

	// Real SQL exceptions before COMMIT must create exactly one terminal
	// record and leave no receipt/job/credential residue.
	t.Run("unexpected_sql_terminal", func(t *testing.T) {
		for i, tc := range []struct {
			name, table, resource string
		}{
			{"receipt", "app.meli_notification_inbox", "49999591"},
			{"credential", "public.perf_c2_u44_attempt", "49999592"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				mustExec(t, ctx, p, `CREATE FUNCTION public.perf_c2_p1_reject() RETURNS trigger LANGUAGE plpgsql AS $p1$
					BEGIN RAISE EXCEPTION 'P1 injected SQL exception'; END; $p1$`)
				defer mustExec(t, ctx, p, "DROP FUNCTION public.perf_c2_p1_reject()")
				mustExec(t, ctx, p, "CREATE TRIGGER perf_c2_p1_reject BEFORE INSERT ON "+tc.table+
					" FOR EACH ROW WHEN (NEW.resource_id='"+tc.resource+"') EXECUTE FUNCTION public.perf_c2_p1_reject()")
				defer mustExec(t, ctx, p, "DROP TRIGGER perf_c2_p1_reject ON "+tc.table)
				event := "c2-p1-" + tc.name
				req := perfCommercialRequest{perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, tc.resource, event), event}
				sink := newPerfC2U44CombinedSink(p, perfC2U44SingleScope(req.identity), true, int32(800+i*50))
				h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
				if err != nil {
					t.Fatal(err)
				}
				results, _, _ := perfCommercialRun(t, ctx, perfTracked(h), []perfCommercialRequest{req}, 0, 1)
				if results[0].status != http.StatusServiceUnavailable || results[0].reason != "persistence_unresolved" {
					t.Fatalf("unexpected SQL error changed original response: %+v", results[0])
				}
				ledger := sink.snapshotLedger()
				if len(ledger) != 1 || ledger[0].Kind != "error_rollback_confirmed" || sink.commitStarted.Load() != 0 {
					t.Fatalf("unexpected SQL terminal evidence: %+v", ledger)
				}
				if perfC2U44ReadAttempt(t, ctx, p, ledger[0].Attempt, req.identity, 1) != "absent_unknown" {
					t.Fatal("failed transaction left attempt credential")
				}
				perfC2U44AssertReceiptJob(t, ctx, p, req.identity, 0)
				sink.assertEvidence(t, "p1_"+tc.name)
			})
		}
	})

	// 1. External guard contention under the combined arm: short hold must
	// recover and commit with a credential; long hold must exhaust the
	// precommit budget without COMMIT, receipt, job or credential residue.
	t.Run("external_guard", func(t *testing.T) {
		for i, tc := range []struct {
			name     string
			hold     time.Duration
			resource string
			want     int
		}{
			{"short_80ms", 80 * time.Millisecond, "49999501", 1},
			{"deadline_600ms", 600 * time.Millisecond, "49999502", 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sink := newPerfC2U44CombinedSink(p, nil, true, int32(100+i*50))
				req := perfCommercialRequest{
					perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, tc.resource, "c2-u44-external-"+tc.name),
					"c2-u44-external-" + tc.name,
				}
				sink.resolve = perfC2U44SingleScope(req.identity)
				h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
				if err != nil {
					t.Fatal(err)
				}
				h = perfTracked(h)
				holder, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
				if err != nil {
					t.Fatal(err)
				}
				defer holder.Close(ctx)
				tx, err := holder.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(ctx)
				if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
					t.Fatal(err)
				}
				released := make(chan error, 1)
				go func() {
					start := time.Now()
					for sink.busyProbes.Load() == 0 && time.Since(start) < time.Second && ctx.Err() == nil {
						time.Sleep(time.Millisecond)
					}
					time.Sleep(tc.hold)
					cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					released <- tx.Rollback(cleanup)
				}()
				results, _, _ := perfCommercialRun(t, ctx, h, []perfCommercialRequest{req}, 0, 1)
				if err := <-released; err != nil {
					t.Fatal(err)
				}
				r := results[0]
				if tc.want == 1 {
					if r.status != http.StatusOK || r.reason != "committed" || sink.commitStarted.Load() != 1 || sink.commitOK.Load() != 1 {
						t.Fatalf("short external guard must recover and commit: %+v", r)
					}
				} else {
					switch {
					case r.status == http.StatusServiceUnavailable && r.reason == "precommit_budget" && sink.commitStarted.Load() == 0:
						// Normal path: budget exhausted and ROLLBACK confirmed.
					case r.status == http.StatusServiceUnavailable && r.reason == "persistence_unresolved" &&
						sink.commitStarted.Load() == 0 && sink.credentialInserted.Load() == 0 &&
						sink.serverTerminations.Load() == 0 && sink.clientDeadlineDuringSQL.Load() == 0 &&
						sink.unconfirmedRollbacks.Load() > 0:
						// Budget expired while a pre-write statement was in
						// flight: no COMMIT, receipt or credential was sent,
						// and without affirmative ROLLBACK the result stays
						// conservatively UNKNOWN instead of being reclassified.
						t.Logf("C2 U44 external case=%s prewrite_budget_race_unknown=true unconfirmed_rollbacks=%d", tc.name, sink.unconfirmedRollbacks.Load())
					default:
						t.Fatalf("long external guard must exhaust precommit budget without COMMIT: %+v", r)
					}
				}
				if sink.busyProbes.Load() == 0 || sink.busyRollbacks.Load() != sink.busyProbes.Load() {
					t.Fatalf("external guard contention/rollback evidence missing: busy=%d rollbacks=%d", sink.busyProbes.Load(), sink.busyRollbacks.Load())
				}
				perfC2U44AssertReceiptJob(t, ctx, p, req.identity, tc.want)
				if got := perfC2U44CredentialRows(t, ctx, p, tc.resource); got != tc.want {
					t.Fatalf("credential rows=%d want=%d", got, tc.want)
				}
				ledger := sink.snapshotLedger()
				committed := 0
				for _, rec := range ledger {
					state := perfC2U44ReadAttempt(t, ctx, p, rec.Attempt, rec.Identity, rec.Epoch)
					switch rec.Kind {
					case "committed":
						committed++
						if state != "accepted_new" {
							t.Fatalf("committed attempt credential=%s", state)
						}
					case "busy_rollback", "precommit_budget_rollback", "rollback_unconfirmed_unknown", "acquire_no_connection", "acquired_no_begin", "begin_unconfirmed_unknown", "error_rollback_confirmed":
						if state != "absent_unknown" {
							t.Fatalf("rolled back attempt left credential: %s", state)
						}
					default:
						t.Fatalf("unexpected attempt kind %q", rec.Kind)
					}
				}
				if committed != tc.want {
					t.Fatalf("committed attempts=%d want=%d", committed, tc.want)
				}
				sink.assertEvidence(t, "external_"+tc.name)
				t.Logf("C2 U44 external case=%s status=%d reason=%s receipt_job=%d busy_probes=%d", tc.name, r.status, r.reason, tc.want, sink.busyProbes.Load())
			})
		}
	})

	// 2. Server-side statement_timeout inside receipt SQL under the bounded
	// budget. Short SQL commits; slow SQL is terminated by the server while
	// the original request context is still live, and only an affirmative
	// ROLLBACK yields precommit_budget. Client deadline stays zero.
	t.Run("receipt_delay", func(t *testing.T) {
		for i, tc := range []struct {
			name     string
			delayMs  int
			resource string
			want     int
		}{
			{"short_80ms", 80, "49999503", 1},
			{"statement_timeout_350ms", 350, "49999504", 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fn := "public.perf_c2_u44_delay_" + tc.name
				trig := "perf_c2_u44_delay_" + tc.name
				mustExec(t, ctx, p, fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN
						PERFORM pg_sleep(%d::double precision / 1000);
						RETURN NEW;
					END; $$`, fn, tc.delayMs))
				defer mustExec(t, ctx, p, "DROP FUNCTION "+fn+"()")
				mustExec(t, ctx, p, fmt.Sprintf(`CREATE TRIGGER %s
					BEFORE INSERT ON app.meli_notification_inbox FOR EACH ROW
					WHEN (NEW.resource_id='%s')
					EXECUTE FUNCTION %s()`, trig, tc.resource, fn))
				defer mustExec(t, ctx, p, "DROP TRIGGER "+trig+" ON app.meli_notification_inbox")
				req := perfCommercialRequest{
					perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, tc.resource, "c2-u44-receipt-"+tc.name),
					"c2-u44-receipt-" + tc.name,
				}
				sink := newPerfC2U44CombinedSink(p, perfC2U44SingleScope(req.identity), true, int32(200+i*50))
				h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
				if err != nil {
					t.Fatal(err)
				}
				results, _, _ := perfCommercialRun(t, ctx, perfTracked(h), []perfCommercialRequest{req}, 0, 1)
				r := results[0]
				if tc.want == 1 {
					if r.status != http.StatusOK || r.reason != "committed" || sink.commitStarted.Load() != 1 ||
						sink.serverTerminations.Load() != 0 || sink.statementTerminations.Load() != 0 {
						t.Fatalf("short receipt SQL must commit without server termination: %+v", r)
					}
				} else {
					if r.status != http.StatusServiceUnavailable || r.reason != "precommit_budget" || r.stage != "receipt_sql" ||
						sink.commitStarted.Load() != 0 || sink.statementTerminations.Load() != 1 || sink.serverTerminations.Load() != 1 ||
						sink.serverRollbacks.Load() != 1 || sink.clientDeadlineDuringSQL.Load() != 0 {
						t.Fatalf("slow receipt SQL must be server-terminated with confirmed rollback: %+v", r)
					}
				}
				perfC2U44AssertReceiptJob(t, ctx, p, req.identity, tc.want)
				if got := perfC2U44CredentialRows(t, ctx, p, tc.resource); got != tc.want {
					t.Fatalf("credential rows=%d want=%d", got, tc.want)
				}
				for _, rec := range sink.snapshotLedger() {
					state := perfC2U44ReadAttempt(t, ctx, p, rec.Attempt, rec.Identity, rec.Epoch)
					if rec.Kind == "committed" {
						if state != "accepted_new" {
							t.Fatalf("committed attempt credential=%s", state)
						}
					} else if state != "absent_unknown" {
						// Missing credential is still reported as unknown, never as
						// proof of rollback; the HTTP rejection came from affirmative
						// server error + ROLLBACK, not from credential absence.
						t.Fatalf("rolled back attempt left credential: %s", state)
					}
				}
				sink.assertEvidence(t, "receipt_"+tc.name)
				t.Logf("C2 U44 receipt case=%s status=%d reason=%s stage=%s stmt_term=%d server_rollbacks=%d client_deadline_sql=%d receipt_job=%d",
					tc.name, r.status, r.reason, r.stage, sink.statementTerminations.Load(), sink.serverRollbacks.Load(), sink.clientDeadlineDuringSQL.Load(), tc.want)
			})
		}
	})

	// 3. Server-side lock_timeout inside receipt SQL under the bounded budget.
	t.Run("lock_timeout", func(t *testing.T) {
		const resource = "49999505"
		const lockKey = -141038990044
		mustExec(t, ctx, p, `CREATE FUNCTION public.perf_c2_u44_lockwait() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				PERFORM pg_advisory_xact_lock(-141038990044::bigint);
				RETURN NEW;
			END; $$`)
		defer mustExec(t, ctx, p, "DROP FUNCTION public.perf_c2_u44_lockwait()")
		mustExec(t, ctx, p, `CREATE TRIGGER perf_c2_u44_lockwait
			BEFORE INSERT ON app.meli_notification_inbox FOR EACH ROW
			WHEN (NEW.resource_id='49999505')
			EXECUTE FUNCTION public.perf_c2_u44_lockwait()`)
		defer mustExec(t, ctx, p, "DROP TRIGGER perf_c2_u44_lockwait ON app.meli_notification_inbox")
		holder, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Close(ctx)
		holderTx, err := holder.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer holderTx.Rollback(ctx)
		if _, err := holderTx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::bigint)", lockKey); err != nil {
			t.Fatal(err)
		}
		req := perfCommercialRequest{
			perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, resource, "c2-u44-lock-timeout"),
			"c2-u44-lock-timeout",
		}
		sink := newPerfC2U44CombinedSink(p, perfC2U44SingleScope(req.identity), true, 300)
		h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
		if err != nil {
			t.Fatal(err)
		}
		results, _, _ := perfCommercialRun(t, ctx, perfTracked(h), []perfCommercialRequest{req}, 0, 1)
		if err := holderTx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		r := results[0]
		if r.status != http.StatusServiceUnavailable || r.reason != "precommit_budget" || r.stage != "receipt_sql" ||
			sink.commitStarted.Load() != 0 || sink.lockTerminations.Load() != 1 || sink.serverTerminations.Load() != 1 ||
			sink.serverRollbacks.Load() != 1 || sink.clientDeadlineDuringSQL.Load() != 0 {
			t.Fatalf("lock_timeout must be server-terminated with confirmed rollback: %+v", r)
		}
		perfC2U44AssertReceiptJob(t, ctx, p, req.identity, 0)
		if got := perfC2U44CredentialRows(t, ctx, p, resource); got != 0 {
			t.Fatalf("credential rows=%d want=0", got)
		}
		for _, rec := range sink.snapshotLedger() {
			if state := perfC2U44ReadAttempt(t, ctx, p, rec.Attempt, rec.Identity, rec.Epoch); state != "absent_unknown" {
				t.Fatalf("rolled back attempt credential=%s", state)
			}
		}
		sink.assertEvidence(t, "lock_timeout")
		t.Logf("C2 U44 lock_timeout status=%d reason=%s stage=%s lock_term=%d server_rollbacks=%d receipt_job=0",
			r.status, r.reason, r.stage, sink.lockTerminations.Load(), sink.serverRollbacks.Load())
	})

	// 4. Real COMMIT uncertainty: a deferred constraint trigger blocks COMMIT
	// on an externally held advisory lock. A short hold commits; a hold past
	// the original deadline keeps UNKNOWN even if the credential/receipt is
	// later found. Explicit redelivery uses a new attempt and generation=1.
	t.Run("commit_gate", func(t *testing.T) {
		const lockKey = -141038990045
		mustExec(t, ctx, p, `CREATE FUNCTION public.perf_c2_u44_commit_gate() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				PERFORM pg_advisory_xact_lock(-141038990045::bigint);
				RETURN NEW;
			END; $$`)
		defer mustExec(t, ctx, p, "DROP FUNCTION public.perf_c2_u44_commit_gate()")
		mustExec(t, ctx, p, `CREATE CONSTRAINT TRIGGER perf_c2_u44_commit_gate
			AFTER INSERT ON app.meli_notification_inbox
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
			WHEN (NEW.resource_id IN ('49999506','49999507'))
			EXECUTE FUNCTION public.perf_c2_u44_commit_gate()`)
		defer mustExec(t, ctx, p, "DROP TRIGGER perf_c2_u44_commit_gate ON app.meli_notification_inbox")

		for i, tc := range []struct {
			name     string
			hold     time.Duration
			resource string
			want     int
		}{
			{"short_80ms", 80 * time.Millisecond, "49999506", 1},
			{"deadline_600ms", 600 * time.Millisecond, "49999507", 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				holder, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
				if err != nil {
					t.Fatal(err)
				}
				defer holder.Close(ctx)
				holderTx, err := holder.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer holderTx.Rollback(ctx)
				if _, err := holderTx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::bigint)", lockKey); err != nil {
					t.Fatal(err)
				}
				req := perfCommercialRequest{
					perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, tc.resource, "c2-u44-commit-"+tc.name),
					"c2-u44-commit-" + tc.name,
				}
				sink := newPerfC2U44CombinedSink(p, perfC2U44SingleScope(req.identity), true, int32(400+i*50))
				h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
				if err != nil {
					t.Fatal(err)
				}
				released := make(chan error, 1)
				go func() {
					time.Sleep(tc.hold)
					cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					released <- holderTx.Rollback(cleanup)
				}()
				results, _, _ := perfCommercialRun(t, ctx, perfTracked(h), []perfCommercialRequest{req}, 0, 1)
				if err := <-released; err != nil {
					t.Fatal(err)
				}
				r := results[0]
				if tc.want == 1 {
					if r.status != http.StatusOK || r.reason != "committed" || sink.commitStarted.Load() != 1 || sink.commitErrors.Load() != 0 {
						t.Fatalf("short COMMIT gate must commit: %+v", r)
					}
					perfC2U44AssertReceiptJob(t, ctx, p, req.identity, 1)
					ledger := sink.snapshotLedger()
					if len(ledger) != 1 || ledger[0].Kind != "committed" || ledger[0].CredentialOutcome != "accepted_new" {
						t.Fatalf("unexpected short commit ledger: %+v", ledger)
					}
					if got := perfC2U44ReadAttempt(t, ctx, p, ledger[0].Attempt, req.identity, 1); got != "accepted_new" {
						t.Fatalf("short commit credential=%s", got)
					}
					if got := perfC2U44CredentialRows(t, ctx, p, tc.resource); got != 1 {
						t.Fatalf("credential rows=%d want=1", got)
					}
					sink.assertEvidence(t, "commit_"+tc.name)
					t.Logf("C2 U44 commit case=%s status=%d reason=%s receipt_job=1 credential=accepted_new", tc.name, r.status, r.reason)
					return
				}
				// Long hold: the original result must remain UNKNOWN.
				if r.status != http.StatusServiceUnavailable || r.reason != "persistence_unresolved" || r.stage != "commit" ||
					sink.commitStarted.Load() != 1 || sink.commitErrors.Load() != 1 {
					t.Fatalf("real COMMIT fault must preserve original UNKNOWN: %+v", r)
				}
				ledger := sink.snapshotLedger()
				if len(ledger) != 1 || ledger[0].Kind != "commit_unknown" || ledger[0].Outcome != "accepted_new" {
					t.Fatalf("unexpected commit fault ledger: %+v", ledger)
				}
				firstAttempt := ledger[0].Attempt
				originalState := perfC2U44ReadAttempt(t, ctx, p, firstAttempt, req.identity, 1)
				if originalState != "accepted_new" && originalState != "absent_unknown" {
					t.Fatalf("original attempt credential=%s", originalState)
				}
				// Atomic receipt/credential evidence: both committed or neither.
				readback := perfFencedReceiptSet(t, p)
				receiptPresent := readback[req.identity]
				if (originalState == "accepted_new") != receiptPresent {
					t.Fatalf("credential/receipt atomicity violated: credential=%s receipt=%t", originalState, receiptPresent)
				}
				// Explicit independent redelivery, not an automatic retry.
				redeliver := newPerfC2U44CombinedSink(p, perfC2U44SingleScope(req.identity), true, int32(450+i*50))
				h2, err := NewReceiverForTopics(testApp, token, redeliver, []string{testOrder})
				if err != nil {
					t.Fatal(err)
				}
				second, _, _ := perfCommercialRun(t, ctx, perfTracked(h2), []perfCommercialRequest{req}, 0, 1)
				if second[0].status != http.StatusOK || second[0].reason != "committed" {
					t.Fatalf("explicit redelivery: %+v", second[0])
				}
				wantSecond := "accepted_duplicate"
				if !receiptPresent {
					wantSecond = "accepted_new"
				}
				secondLedger := redeliver.snapshotLedger()
				if len(secondLedger) != 1 || secondLedger[0].Kind != "committed" || secondLedger[0].CredentialOutcome != wantSecond {
					t.Fatalf("redelivery ledger=%+v want=%s", secondLedger, wantSecond)
				}
				secondAttempt := secondLedger[0].Attempt
				if got := perfC2U44ReadAttempt(t, ctx, p, secondAttempt, req.identity, 1); got != wantSecond {
					t.Fatalf("redelivery credential=%s want=%s", got, wantSecond)
				}
				if got := perfC2U44ReadAttempt(t, ctx, p, firstAttempt, req.identity, 1); got != originalState {
					t.Fatalf("redelivery rewrote original attempt credential: %s -> %s", originalState, got)
				}
				// Negative controls: the credential cannot cross attempt, scope
				// or epoch.
				wrong := req.identity
				wrong.owner = testOwnerB
				if perfC2U44ReadAttempt(t, ctx, p, secondAttempt, wrong, 1) != "absent_unknown" ||
					perfC2U44ReadAttempt(t, ctx, p, secondAttempt, req.identity, 2) != "absent_unknown" ||
					perfC2U44ReadAttempt(t, ctx, p, secondAttempt+1000, req.identity, 1) != "absent_unknown" ||
					perfC2U44ReadAttempt(t, ctx, p, firstAttempt, req.identity, 1) != originalState {
					t.Fatal("credential crossed attempt, owner, or epoch")
				}
				perfC2U44AssertReceiptJob(t, ctx, p, req.identity, 1)
				if got := perfC2U44CredentialRows(t, ctx, p, tc.resource); got != 1 {
					t.Fatalf("credential rows=%d want=1", got)
				}
				// Reuse of a committed attempt id must not overwrite evidence.
				reuseTx, err := p.DB.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer reuseTx.Rollback(ctx)
				_, reuseErr := reuseTx.Exec(ctx, perfC2U44CredentialSQL,
					secondAttempt, req.identity.store, req.identity.owner, req.identity.parent,
					req.identity.app, req.identity.user, req.identity.topic, req.identity.resource,
					req.identity.key, 1, "accepted_duplicate")
				var pgErr *pgconn.PgError
				if !errors.As(reuseErr, &pgErr) || pgErr.Code != "23505" {
					t.Fatalf("attempt id reuse must fail with unique_violation, got %v", reuseErr)
				}
				if got := perfC2U44ReadAttempt(t, ctx, p, secondAttempt, req.identity, 1); got != wantSecond {
					t.Fatalf("attempt reuse rewrote evidence: %s", got)
				}
				sink.assertEvidence(t, "commit_"+tc.name)
				t.Logf("C2 U44 commit case=%s original_http=%d original_reason=%s original_credential=%s readback_receipt=%t explicit_redelivery_http=%d redelivery_credential=%s generation=1 reuse_rejected=true original_ack_unchanged=true",
					tc.name, r.status, r.reason, originalState, receiptPresent, second[0].status, wantSecond)
			})
		}
	})

	// 5. The original admission lock semantics are preserved: one real COMMIT
	// blocked past the deadline keeps its original UNKNOWN, while the seven
	// followers consume the bounded precommit budget without COMMIT, receipt
	// or credential, and no database connection is held while waiting.
	t.Run("commit_deadline_followers", func(t *testing.T) {
		const resource = "49999510"
		const lockKey = -141038990046
		mustExec(t, ctx, p, `CREATE FUNCTION public.perf_c2_u44_follower_gate() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				PERFORM pg_advisory_xact_lock(-141038990046::bigint);
				RETURN NEW;
			END; $$`)
		defer mustExec(t, ctx, p, "DROP FUNCTION public.perf_c2_u44_follower_gate()")
		mustExec(t, ctx, p, `CREATE CONSTRAINT TRIGGER perf_c2_u44_follower_gate
			AFTER INSERT ON app.meli_notification_inbox
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
			WHEN (NEW.resource_id='49999510')
			EXECUTE FUNCTION public.perf_c2_u44_follower_gate()`)
		defer mustExec(t, ctx, p, "DROP TRIGGER perf_c2_u44_follower_gate ON app.meli_notification_inbox")

		requests := make([]perfCommercialRequest, 8)
		requests[0] = perfCommercialRequest{
			perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, resource, "c2-u44-follower-first"),
			"c2-u44-follower-first",
		}
		scopes := map[perfC2U44ScopeKey]perfIdentity{perfC2U44Key(requests[0].identity): requests[0].identity}
		for i := 1; i < len(requests); i++ {
			store, owner, parent, child := testStoreA, testOwnerA, testParentA, testChildA
			if i%2 == 1 {
				store, owner, parent, child = testStoreB, testOwnerB, testParentB, testChildB
			}
			event := fmt.Sprintf("c2-u44-follower-%d", i)
			requests[i] = perfCommercialRequest{
				perfEventIdentity(store, owner, parent, child, testShipment, fmt.Sprint(49999510+i), event),
				event,
			}
			scopes[perfC2U44Key(requests[i].identity)] = requests[i].identity
		}
		p.Observations = NewReceiptObservations()
		sink := newPerfC2U44CombinedSink(p, perfC2U44MapScope(scopes), true, 600)
		h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder, testShipment})
		if err != nil {
			t.Fatal(err)
		}
		h = perfTracked(h)
		initial := perfReceiptSet(t, ctx, p)
		holder, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Close(context.Background())
		holderTx, err := holder.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer holderTx.Rollback(context.Background())
		if _, err := holderTx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::bigint)", lockKey); err != nil {
			t.Fatal(err)
		}
		pid := int32(holder.PgConn().PID())
		first := make(chan perfCommercialResult, 1)
		go func() {
			results, _, _ := perfCommercialRun(t, ctx, h, requests[:1], 0, 1)
			first <- results[0]
		}()
		firstRead := false
		defer func() {
			_ = holderTx.Rollback(context.Background())
			if !firstRead {
				<-first
			}
		}()
		barrierCtx, cancel := context.WithTimeout(ctx, ackBudget)
		defer cancel()
		for {
			var waiting bool
			err := holderTx.QueryRow(barrierCtx, `SELECT EXISTS (
				SELECT 1 FROM pg_locks WHERE locktype='advisory' AND NOT granted
				AND $1::int=ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting)
			if err != nil {
				t.Fatalf("real COMMIT barrier not observed: %v", err)
			}
			if waiting {
				break
			}
			select {
			case <-barrierCtx.Done():
				t.Fatal("real COMMIT barrier not reached before deadline")
			case <-time.After(2 * time.Millisecond):
			}
		}
		released := make(chan error, 1)
		go func() {
			time.Sleep(600 * time.Millisecond)
			cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			released <- holderTx.Rollback(cleanup)
		}()
		followers, _, _ := perfCommercialRun(t, ctx, h, requests[1:], 100, 7)
		firstResult := <-first
		firstRead = true
		if err := <-released; err != nil {
			t.Fatal(err)
		}
		if err := holder.Close(ctx); err != nil {
			t.Fatal(err)
		}
		results := append([]perfCommercialResult{firstResult}, followers...)
		summary := perfCommercialReconcile(t, ctx, p, "c2_u44_followers", requests, results, initial)
		if firstResult.status != http.StatusServiceUnavailable || firstResult.reason != "persistence_unresolved" ||
			firstResult.stage != "commit" || summary.uncertain != 1 {
			t.Fatalf("real COMMIT fault must preserve original UNKNOWN: %+v summary=%+v", firstResult, summary)
		}
		for i, r := range followers {
			if r.status != http.StatusServiceUnavailable || r.reason != "precommit_budget" {
				t.Fatalf("follower %d must be precommit_budget, got %+v", i+1, r)
			}
		}
		if sink.commitStarted.Load() != 1 || sink.peakActive.Load() > 1 || sink.peakWaiting.Load() < 2 {
			t.Fatalf("bounded follower contract violated: commits=%d peak_active=%d peak_waiters=%d",
				sink.commitStarted.Load(), sink.peakActive.Load(), sink.peakWaiting.Load())
		}
		if sink.serverTerminations.Load() != 0 {
			t.Fatalf("unexpected server termination under commit gate: %d", sink.serverTerminations.Load())
		}
		// Conservation: followers never persisted anything; the first request
		// keeps its original 503 even if readback finds its receipt/credential.
		readback := perfFencedReceiptSet(t, p)
		for _, req := range requests[1:] {
			if readback[req.identity] {
				t.Fatalf("follower persisted a receipt after precommit rejection: %+v", req.identity)
			}
			perfC2U44AssertReceiptJob(t, ctx, p, req.identity, 0)
			if got := perfC2U44CredentialRows(t, ctx, p, req.identity.resource); got != 0 {
				t.Fatalf("follower left credential rows: %d", got)
			}
		}
		ledger := sink.snapshotLedger()
		var firstKind string
		for _, rec := range ledger {
			state := perfC2U44ReadAttempt(t, ctx, p, rec.Attempt, rec.Identity, rec.Epoch)
			switch rec.Kind {
			case "commit_unknown":
				firstKind = rec.Kind
				if state != "accepted_new" && state != "absent_unknown" {
					t.Fatalf("first attempt credential=%s", state)
				}
				if (state == "accepted_new") != readback[rec.Identity] {
					t.Fatalf("first attempt credential/receipt mismatch: %s vs %t", state, readback[rec.Identity])
				}
				t.Logf("C2 U44 followers first_attempt=%d original_http=%d original_reason=%s credential=%s readback_receipt=%t",
					rec.Attempt, firstResult.status, firstResult.reason, state, readback[rec.Identity])
			case "busy_rollback", "precommit_budget_rollback":
				if state != "absent_unknown" {
					t.Fatalf("rolled back follower attempt left credential: %s", state)
				}
			default:
				t.Fatalf("unexpected follower attempt kind %q", rec.Kind)
			}
		}
		if firstKind != "commit_unknown" {
			t.Fatal("missing original commit_unknown attempt record")
		}
		sink.assertEvidence(t, "commit_deadline_followers")
	})

	// 6. Scope mismatch must fail closed and the credential must be bound to
	// the complete receipt identity and fixture epoch.
	t.Run("scope_and_epoch", func(t *testing.T) {
		const resource = "49999520"
		valid := perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, resource, "c2-u44-scope-valid")
		sink := newPerfC2U44CombinedSink(p, perfC2U44SingleScope(valid), true, 700)
		h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
		if err != nil {
			t.Fatal(err)
		}
		h = perfTracked(h)
		// A different authorized child of another store does not match the
		// candidate scope: ErrScope -> 403, no receipt, no credential.
		assertACK(t, h, http.StatusForbidden, testOrder, resource, testChildB, "c2-u44-scope-foreign")
		perfC2U44AssertReceiptJob(t, ctx, p, perfEventIdentity(testStoreB, testOwnerB, testParentB, testChildB, testOrder, resource, "c2-u44-scope-foreign"), 0)
		if got := perfC2U44CredentialRows(t, ctx, p, resource); got != 0 {
			t.Fatalf("scope mismatch wrote credential rows: %d", got)
		}
		assertACK(t, h, http.StatusOK, testOrder, resource, testChildA, "c2-u44-scope-valid")
		ledger := sink.snapshotLedger()
		if len(ledger) != 1 || ledger[0].Kind != "committed" {
			t.Fatalf("unexpected scope ledger: %+v", ledger)
		}
		if got := perfC2U44ReadAttempt(t, ctx, p, ledger[0].Attempt, valid, 1); got != "accepted_new" {
			t.Fatalf("valid credential=%s", got)
		}
		wrong := valid
		wrong.user = testChildB
		if perfC2U44ReadAttempt(t, ctx, p, ledger[0].Attempt, wrong, 1) != "absent_unknown" ||
			perfC2U44ReadAttempt(t, ctx, p, ledger[0].Attempt, valid, 2) != "absent_unknown" ||
			perfC2U44ReadAttempt(t, ctx, p, ledger[0].Attempt+1, valid, 1) != "absent_unknown" {
			t.Fatal("credential crossed scope, epoch, or attempt identity")
		}
		perfC2U44AssertReceiptJob(t, ctx, p, valid, 1)
		if got := perfC2U44CredentialRows(t, ctx, p, resource); got != 1 {
			t.Fatalf("credential rows=%d want=1", got)
		}
		sink.assertEvidence(t, "scope_and_epoch")
	})
}
