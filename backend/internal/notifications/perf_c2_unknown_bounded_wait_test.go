package notifications

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// U4.2 is a single-process, test-only candidate. The real receiver's eight
// slots and 400ms deadline are unchanged. Reserve 100ms of that deadline
// for COMMIT as an experimental value, not a production recommendation.
const (
	perfC2CommitReserve = 100 * time.Millisecond
	perfC2ProbeBackoff  = 10 * time.Millisecond
)

var errC2PrecommitBudget = errors.New("test-only precommit budget exhausted")

type perfC2BoundedSink struct {
	p                 PostgresInbox
	gate              chan struct{}
	waiting           atomic.Int64
	peakWaiting       atomic.Int64
	active            atomic.Int64
	peakActive        atomic.Int64
	probes            atomic.Int64
	busyProbes        atomic.Int64
	commitStarted     atomic.Int64
	minCommitBudgetNS atomic.Int64
	serverTimeout     bool // U4.3 isolated arm only
	statementAborts   atomic.Int64
	lockAborts        atomic.Int64
}

func newPerfC2BoundedSink(p PostgresInbox) *perfC2BoundedSink {
	return &perfC2BoundedSink{p: p, gate: make(chan struct{}, 1)}
}

func perfC2Max(dst *atomic.Int64, n int64) {
	for old := dst.Load(); n > old && !dst.CompareAndSwap(old, n); old = dst.Load() {
	}
}

func (s *perfC2BoundedSink) Enqueue(ctx context.Context, e Event) error {
	err := perfTrackEnqueue(ctx, e, s.enqueue)
	if errors.Is(err, errC2PrecommitBudget) {
		if w, ok := ctx.Value(perfReasonKey{}).(*perfReasonWriter); ok {
			w.reason = "precommit_budget"
		}
	}
	return err
}

func (s *perfC2BoundedSink) enqueue(ctx context.Context, e Event) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("U4.2 requires the original receiver deadline")
	}
	cutoff := deadline.Add(-perfC2CommitReserve)
	prep, cancel := context.WithDeadline(ctx, cutoff)
	defer cancel()

	// Waiting consumes an existing receiver slot, but no database connection.
	// No new queue of HTTP requests is introduced outside the eight slots.
	perfC2Max(&s.peakWaiting, s.waiting.Add(1))
	select {
	case s.gate <- struct{}{}:
		s.waiting.Add(-1)
	case <-prep.Done():
		s.waiting.Add(-1)
		return errC2PrecommitBudget
	}
	defer func() { <-s.gate }()
	beginBefore := cutoff
	for {
		if prep.Err() != nil || !time.Now().Before(beginBefore) {
			return errC2PrecommitBudget
		}
		retry, err := s.attempt(ctx, prep, cutoff, beginBefore, e)
		if !retry {
			return err
		}
		// A busy probe has explicitly rolled back and returned its connection.
		// Do not start a fresh retry in the final partial probe interval: BEGIN
		// itself may time out without a confirmed outcome. A busy rollback is
		// known; it is not evidence about a subsequently dispatched BEGIN.
		beginBefore = cutoff.Add(-perfC2ProbeBackoff)
		// This bounded backoff never holds a transaction or a pool connection.
		timer := time.NewTimer(perfC2ProbeBackoff)
		select {
		case <-prep.Done():
			timer.Stop()
			return errC2PrecommitBudget
		case <-timer.C:
		}
	}
}

func (s *perfC2BoundedSink) attempt(ctx, prep context.Context, cutoff, beginBefore time.Time, e Event) (bool, error) {
	conn, err := s.p.DB.Acquire(prep)
	if err != nil {
		if prep.Err() != nil {
			return false, errC2PrecommitBudget // No connection, no write.
		}
		return false, err
	}
	perfC2Max(&s.peakActive, s.active.Add(1))
	defer s.active.Add(-1)
	defer conn.Release()
	// Getting a connection does not dispatch SQL. Recheck after Acquire: it
	// may return a connection just as the preparation budget expires.
	if prep.Err() != nil || !time.Now().Before(beginBefore) {
		return false, errC2PrecommitBudget
	}
	tx, err := conn.Begin(prep)
	if err != nil {
		return false, err // Conservative: do not reinterpret driver errors.
	}
	defer tx.Rollback(ctx)
	// A budget rejection after BEGIN requires affirmative rollback evidence.
	// No COMMIT may have been sent on this branch.
	rejectBudget := func() (bool, error) {
		if err := tx.Rollback(ctx); err != nil {
			return false, fmt.Errorf("precommit rollback not confirmed: %w", err)
		}
		return false, errC2PrecommitBudget
	}
	s.probes.Add(1)
	var synchronous string
	var acquired bool
	err = tx.QueryRow(prep, `SELECT set_config('synchronous_commit','on',true),
		pg_try_advisory_xact_lock($1)`, pgx.QueryExecModeExec, int64(queueAdmissionLock)).Scan(&synchronous, &acquired)
	if err != nil {
		if prep.Err() != nil {
			return rejectBudget()
		}
		return false, err
	}
	if synchronous != "on" {
		return false, errors.New("U4.2 synchronous commit not established")
	}
	if !acquired {
		if err := tx.Rollback(ctx); err != nil {
			return false, err
		}
		s.busyProbes.Add(1)
		return true, nil
	}
	if prep.Err() != nil || !time.Now().Before(cutoff) {
		return rejectBudget()
	}
	if s.serverTimeout {
		// Leave 50ms before the existing preparation cutoff for a server
		// error to reach the client. This does not reset the outer deadline.
		remaining := time.Until(cutoff) - 50*time.Millisecond
		if remaining < time.Millisecond {
			return rejectBudget()
		}
		lock := min(remaining, 150*time.Millisecond)
		if _, err := tx.Exec(prep, `SELECT set_config('statement_timeout',$1,true),
			set_config('lock_timeout',$2,true)`,
			pgx.QueryExecModeExec, fmt.Sprint(remaining.Milliseconds())+"ms", fmt.Sprint(lock.Milliseconds())+"ms"); err != nil {
			return false, err
		}
	}
	if _, err := enqueueReceiptOutcome(prep, tx, e, "webhook", webhookReceiptSQL, pgx.QueryExecModeExec); err != nil {
		var pgErr *pgconn.PgError
		if s.serverTimeout && errors.As(err, &pgErr) && (pgErr.Code == "57014" || pgErr.Code == "55P03") {
			// Require server error, still-live request context, and affirmative
			// ROLLBACK. Missing evidence remains persistence_unresolved.
			if ctx.Err() != nil {
				return false, err
			}
			if rollbackErr := tx.Rollback(ctx); rollbackErr != nil {
				return false, fmt.Errorf("U4.3 rollback unconfirmed: %w", rollbackErr)
			}
			if pgErr.Code == "57014" {
				s.statementAborts.Add(1)
			} else {
				s.lockAborts.Add(1)
			}
			return false, errC2PrecommitBudget
		}
		if prep.Err() != nil {
			return rejectBudget()
		}
		return false, err
	}
	// Both receipt SQL and guard acquisition must fit before the cutoff.
	// No fresh timeout is created for COMMIT; use the original deadline.
	remaining := time.Until(cutoff.Add(perfC2CommitReserve))
	if prep.Err() != nil || remaining < perfC2CommitReserve {
		return rejectBudget()
	}
	for old := s.minCommitBudgetNS.Load(); (old == 0 || remaining.Nanoseconds() < old) &&
		!s.minCommitBudgetNS.CompareAndSwap(old, remaining.Nanoseconds()); old = s.minCommitBudgetNS.Load() {
	}
	if s.serverTimeout {
		// Transaction-local statement timeout otherwise also applies to
		// COMMIT. Remove it before rechecking the original reserve.
		if _, err := tx.Exec(prep, "SELECT set_config('statement_timeout','0',true), set_config('lock_timeout','0',true)", pgx.QueryExecModeExec); err != nil {
			return false, err
		}
		remaining = time.Until(cutoff.Add(perfC2CommitReserve))
		if prep.Err() != nil || remaining < perfC2CommitReserve {
			return rejectBudget()
		}
	}
	s.commitStarted.Add(1)
	return false, tx.Commit(ctx) // Any error here remains UNKNOWN.
}

func (s *perfC2BoundedSink) assertEvidence(t *testing.T, name string) {
	t.Helper()
	if s.active.Load() != 0 || s.waiting.Load() != 0 || len(s.gate) != 0 ||
		s.peakActive.Load() > 1 || s.peakWaiting.Load() > 8 {
		t.Fatal("U4.2 candidate exceeded or leaked its local gate/connection budget")
	}
	minBudget := time.Duration(s.minCommitBudgetNS.Load())
	if s.commitStarted.Load() > 0 && minBudget < perfC2CommitReserve {
		t.Fatalf("commit reserve violated: %s", minBudget)
	}
	t.Logf("C2 U42 budget case=%s peak_waiters=%d peak_candidate_connections=%d probes=%d busy_probes=%d commit_started=%d min_budget_at_commit_check=%s reserve=%s",
		name, s.peakWaiting.Load(), s.peakActive.Load(), s.probes.Load(), s.busyProbes.Load(), s.commitStarted.Load(), minBudget, perfC2CommitReserve)
}

// External, non-cooperating writer holds the real DB lock. Prove that a
// confirmed busy probe is rolled back, that repeated probes are bounded,
// and that the candidate cannot bypass the DB lock via its local gate.
func perfC2BoundedExternalGuard(t *testing.T) {
	t.Run("begin_boundary", perfC2BoundedBeginBoundary)
	for _, hold := range []time.Duration{80 * time.Millisecond, 600 * time.Millisecond} {
		t.Run(hold.String(), func(t *testing.T) {
			ctx, p := testDatabase(t)
			seedStores(t, ctx, p)
			p = perfTracedPool(t, ctx, p)
			defer cleanStores(t, ctx, p)
			sink := newPerfC2BoundedSink(p)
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
			req := perfCommercialRequest{
				perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, "49999301", "c2-external-guard"),
				"c2-external-guard",
			}
			// Release timing begins only once the first busy probe is confirmed.
			// The observer stays on its own connection, not the admission pool.
			released := make(chan error, 1)
			go func() {
				start := time.Now()
				for sink.busyProbes.Load() == 0 && time.Since(start) < time.Second && ctx.Err() == nil {
					time.Sleep(time.Millisecond)
				}
				time.Sleep(hold)
				cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				released <- tx.Rollback(cleanup)
			}()
			results, _, _ := perfCommercialRun(t, ctx, h, []perfCommercialRequest{req}, 0, 1)
			if err := <-released; err != nil {
				t.Fatal(err)
			}
			if sink.busyProbes.Load() == 0 || sink.probes.Load() < 2 {
				t.Fatal("external guard was not actually contended and retried")
			}
			r := results[0]
			want := 0
			if hold < ackBudget {
				if r.status != http.StatusOK || r.reason != "committed" {
					t.Fatalf("short external guard must recover: %+v", r)
				}
				want = 1
			} else if r.status != http.StatusServiceUnavailable || r.reason != "precommit_budget" || sink.commitStarted.Load() != 0 {
				t.Fatalf("long external guard must exhaust precommit budget without COMMIT: %+v", r)
			}
			actual := perfFencedReceiptSet(t, p)
			if len(actual) != want || actual[req.identity] != (want == 1) {
				t.Fatal("external guard receipt conservation failed")
			}
			assertCount(t, ctx, p, want, "SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND resource_id=$2 AND generation=1", req.identity.store, req.identity.resource)
			sink.assertEvidence(t, "external_"+hold.String())
			t.Logf("C2 U42 external hold=%s status=%d reason=%s receipt_job=%d", hold, r.status, r.reason, want)
		})
	}
}

// The reserve must constrain actual receipt SQL as well as local waiting.
// Delay INSERT before COMMIT, then prove no COMMIT was attempted once the
// preparation budget ran out. Driver cancellation may prevent affirmative
// rollback; in that case retain UNKNOWN rather than manufacture rejection.
func perfC2BoundedReceiptBudget(t *testing.T) {
	for _, delay := range []int{80, 350} {
		t.Run(fmt.Sprint(delay), func(t *testing.T) {
			ctx, p := testDatabase(t)
			seedStores(t, ctx, p)
			p = perfTracedPool(t, ctx, p)
			defer cleanStores(t, ctx, p)
			mustExec(t, ctx, p, fmt.Sprintf(`CREATE FUNCTION public.perf_c2_receipt_delay() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					PERFORM pg_sleep(%d::double precision / 1000);
					RETURN NEW;
				END; $$`, delay))
			defer mustExec(t, ctx, p, "DROP FUNCTION public.perf_c2_receipt_delay()")
			mustExec(t, ctx, p, `CREATE TRIGGER perf_c2_receipt_delay
				BEFORE INSERT ON app.meli_notification_inbox FOR EACH ROW
				WHEN (NEW.resource_id='49999302')
				EXECUTE FUNCTION public.perf_c2_receipt_delay()`)
			defer mustExec(t, ctx, p, "DROP TRIGGER perf_c2_receipt_delay ON app.meli_notification_inbox")
			sink := newPerfC2BoundedSink(p)
			h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
			if err != nil {
				t.Fatal(err)
			}
			req := perfCommercialRequest{
				perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, "49999302", "c2-slow-receipt"),
				"c2-slow-receipt",
			}
			results, _, _ := perfCommercialRun(t, ctx, perfTracked(h), []perfCommercialRequest{req}, 0, 1)
			r := results[0]
			want := 0
			if delay == 80 {
				if r.status != 200 || r.reason != "committed" || sink.commitStarted.Load() != 1 {
					t.Fatalf("short receipt SQL must commit: %+v", r)
				}
				want = 1
			} else {
				if r.status != 503 || (r.reason != "precommit_budget" && r.reason != "persistence_unresolved") ||
					r.stage != "receipt_sql" || sink.commitStarted.Load() != 0 {
					t.Fatalf("slow receipt must not enter COMMIT: %+v", r)
				}
			}
			actual := perfFencedReceiptSet(t, p)
			if len(actual) != want || actual[req.identity] != (want == 1) {
				t.Fatal("slow receipt conservation failed")
			}
			assertCount(t, ctx, p, want, "SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND resource_id=$2 AND generation=1", req.identity.store, req.identity.resource)
			sink.assertEvidence(t, "receipt_"+fmt.Sprint(delay))
			t.Logf("C2 U42 receipt delay_ms=%d status=%d reason=%s stage=%s phases=%s receipt_job=%d", delay, r.status, r.reason, r.stage, r.phases, want)
		})
	}
}
