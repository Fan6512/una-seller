package notifications

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Test-only observer for the unmodified baseline Enqueue path. It reuses the
// same perfTrackEnqueue wrapper as the existing traffic baseline, records the
// client-side phase trace of each request, and changes no runtime behavior.
type perfC2U44BaselineSink struct {
	p       PostgresInbox
	mu      sync.Mutex
	timings []perfC2U44RequestTiming
}

func (s *perfC2U44BaselineSink) Enqueue(ctx context.Context, e Event) error {
	var trace *perfQueryTrace
	err := perfTrackEnqueue(ctx, e, func(c context.Context, ev Event) error {
		trace, _ = c.Value(perfQueryTraceKey{}).(*perfQueryTrace)
		return s.p.Enqueue(c, ev)
	})
	if trace != nil {
		s.mu.Lock()
		s.timings = append(s.timings, perfC2U44RequestTiming{
			Acquire:    trace.acquire,
			Admission:  trace.admission,
			ReceiptSQL: trace.receipt,
			Commit:     trace.commit,
			Attempts:   1,
		})
		s.mu.Unlock()
	}
	return err
}

func (s *perfC2U44BaselineSink) snapshot() []perfC2U44RequestTiming {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]perfC2U44RequestTiming(nil), s.timings...)
}

// perfC2U44CredentialEvidenceClass keeps confirmed rollback evidence separate
// from attempts whose rollback was not confirmed. Readback is observational:
// absence or an in-flight guard never upgrades UNKNOWN to a definite rejection.
func perfC2U44CredentialEvidenceClass(kind, expected, state string) string {
	switch kind {
	case "committed":
		if expected != "" && state == expected {
			return "committed"
		}
	case "busy_rollback", "precommit_budget_rollback", "server_timeout_rollback", "error_rollback_confirmed":
		if state == "absent_unknown" {
			return "confirmed_rollback_absent"
		}
	case "acquire_no_connection":
		if state == "absent_unknown" {
			return "no_transaction_absent"
		}
	case "acquired_no_begin":
		if expected == "" && state == "absent_unknown" {
			return "no_transaction_absent"
		}
	case "rollback_unconfirmed_unknown", "commit_unknown", "server_error_client_deadline_unknown", "begin_unconfirmed_unknown":
		if expected != "" && state == expected {
			return "unknown_present"
		}
		switch state {
		case "absent_unknown":
			return "unknown_absent"
		case "inflight_unknown":
			return "unknown_inflight"
		}
	}
	return "invalid"
}

func perfC2U44Quantile(a []time.Duration, p int) string {
	if len(a) == 0 {
		return "NA"
	}
	b := append([]time.Duration(nil), a...)
	slices.Sort(b)
	idx := (len(b)*p+99)/100 - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(b) {
		idx = len(b) - 1
	}
	return b[idx].String()
}

func TestPERFC2U44CredentialEvidenceClassification(t *testing.T) {
	cases := []struct {
		kind, expected, state, want string
	}{
		{"committed", "accepted_new", "accepted_new", "committed"},
		{"acquire_no_connection", "", "absent_unknown", "no_transaction_absent"},
		{"acquired_no_begin", "", "absent_unknown", "no_transaction_absent"},
		{"acquired_no_begin", "", "inflight_unknown", "invalid"},
		{"acquired_no_begin", "accepted_new", "accepted_new", "invalid"},
		{"begin_unconfirmed_unknown", "", "absent_unknown", "unknown_absent"},
		{"error_rollback_confirmed", "", "absent_unknown", "confirmed_rollback_absent"},
		{"busy_rollback", "", "absent_unknown", "confirmed_rollback_absent"},
		{"precommit_budget_rollback", "accepted_new", "absent_unknown", "confirmed_rollback_absent"},
		{"rollback_unconfirmed_unknown", "", "absent_unknown", "unknown_absent"},
		{"rollback_unconfirmed_unknown", "", "inflight_unknown", "unknown_inflight"},
		{"rollback_unconfirmed_unknown", "accepted_new", "accepted_new", "unknown_present"},
		{"commit_unknown", "accepted_new", "accepted_new", "unknown_present"},
		{"commit_unknown", "accepted_new", "absent_unknown", "unknown_absent"},
		{"server_error_client_deadline_unknown", "", "absent_unknown", "unknown_absent"},
	}
	for _, tc := range cases {
		if got := perfC2U44CredentialEvidenceClass(tc.kind, tc.expected, tc.state); got != tc.want {
			t.Errorf("kind=%s expected=%s state=%s: got %s want %s", tc.kind, tc.expected, tc.state, got, tc.want)
		}
	}
	if got := perfC2U44CredentialEvidenceClass("rollback_unconfirmed_unknown", "", "absent_unknown"); got == "confirmed_rollback_absent" {
		t.Fatal("unconfirmed rollback was misclassified as confirmed")
	}
}

// U4.4-B: strict A/B comparison of the original open_r100_d50 load.
// A = unmodified baseline PostgresInbox.Enqueue; B = U4.4 combined candidate.
// Both arms run in the same process, on the same PG17 instance, with the same
// receiver slots/deadline, pool configuration and request identity sequence.
// Rounds alternate A/B order; each arm runs a cold (fresh pool) and a warm
// (same pool/connections) pass. UNKNOWN outcomes keep their original
// classification; readback never rewrites an ACK.
func TestPERFC2U44OpenR100D50AB(t *testing.T) {
	perfC2RunLoadAB(t, "open_r100_d50", 100, 50)
}

// U4.5 diagnostic: retain the original baseline gate, compare the same
// 1000 distinct requests at 500 rps with the U4.4 combined candidate.
func TestPERFC2U45OpenR500AB(t *testing.T) {
	perfC2RunLoadAB(t, "open_r500", 500, 0)
}

func perfC2RunLoadAB(t *testing.T, name string, rate, duplicateTarget int) {
	t.Helper()
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	perfSeedSevenStores(t, ctx, p)
	mustExec(t, ctx, p, perfC2U44CredentialTable)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := p.DB.Exec(cleanup, "DROP TABLE IF EXISTS public.perf_c2_u44_attempt"); err != nil {
			t.Errorf("drop U4.4 credential table: %v", err)
		}
	})

	topics := []string{testOrder, testShipment, "marketplace_claims"}
	identity := func(child int, topic, resource, event string) perfIdentity {
		store := child / 5
		return perfEventIdentity(fmt.Sprintf("99000000-0000-4000-8000-%012d", 200+store),
			fmt.Sprintf("99000000-0000-4000-8000-%012d", 100+store), fmt.Sprint(81000+store),
			fmt.Sprint(82000+child), topic, resource, event)
	}
	n := rate * 2
	requests := make([]perfCommercialRequest, n)
	for i := 0; i < n; i++ {
		child := i % 35
		topic := topics[(i/35)%len(topics)]
		resource := fmt.Sprint(3000000 + i)
		event := fmt.Sprintf("perf-%d", i)
		if i%100 < duplicateTarget {
			resource, event = "999", "perf-retry"
		}
		requests[i] = perfCommercialRequest{identity: identity(child, topic, resource, event), event: event}
	}
	seeds := make([]perfCommercialRequest, 0, 105)
	if duplicateTarget != 0 {
		for child := 0; child < 35; child++ {
			for _, topic := range topics {
				seeds = append(seeds, perfCommercialRequest{identity: identity(child, topic, "999", "perf-retry"), event: "perf-retry"})
			}
		}
	}
	scopes := make(map[perfC2U44ScopeKey]perfIdentity, len(seeds)+n)
	for _, r := range seeds {
		scopes[perfC2U44Key(r.identity)] = r.identity
	}
	for _, r := range requests {
		scopes[perfC2U44Key(r.identity)] = r.identity
	}
	var pgVersion string
	if err := p.DB.QueryRow(ctx, "SELECT version()").Scan(&pgVersion); err != nil {
		t.Fatal(err)
	}
	head := os.Getenv("GITHUB_SHA")
	if head == "" {
		head = "local-not-ci"
	}
	runner := strings.Join([]string{os.Getenv("RUNNER_NAME"), os.Getenv("RUNNER_OS"), os.Getenv("RUNNER_ARCH")}, "/")
	seed := int64(28944)
	t.Logf("PERF-C2 U44 ab_config case=%s head=%s runner=%q go=%s pg=%q pool_max=%d pool_min=%d seed=%d receiver_slots=8 ack_budget=%s rate=%d concurrency=32 duplicate_target=%d requests=%d rounds=3 cache_modes=cold,warm order=alternating reserve=%s backoff=%s server_timeout=true",
		name, head, runner, runtime.Version(), pgVersion, p.DB.Config().MaxConns, p.DB.Config().MinConns, seed,
		ackBudget, rate, duplicateTarget, n, perfC2CommitReserve, perfC2ProbeBackoff)

	for round := 1; round <= 3; round++ {
		arms := []string{"A", "B"}
		if round%2 == 0 {
			arms = []string{"B", "A"}
		}
		for idx, arm := range arms {
			arm, order := arm, idx+1
			t.Run(fmt.Sprintf("arm_%s_round_%d", arm, round), func(t *testing.T) {
				ctx, p := testDatabase(t)
				p = perfTracedPool(t, ctx, p)
				for ci, cache := range []string{"cold", "warm"} {
					cache, ci := cache, ci
					t.Run(cache, func(t *testing.T) {
						perfC2U44RunAB(t, ctx, p, name, rate, duplicateTarget, arm, cache, round, order, ci, seeds, requests, scopes, head, runner, pgVersion, seed)
					})
				}
			})
		}
	}
}

func perfC2U44RunAB(t *testing.T, ctx context.Context, p PostgresInbox, name string, rate, duplicateTarget int, arm, cache string, round, order, cacheIndex int, seeds, requests []perfCommercialRequest, scopes map[perfC2U44ScopeKey]perfIdentity, head, runner, pgVersion string, seed int64) {
	t.Helper()
	topics := []string{testOrder, testShipment, "marketplace_claims"}
	perfResetQueues(t, ctx, p)
	mustExec(t, ctx, p, "TRUNCATE public.perf_c2_u44_attempt")

	var h http.Handler
	var baseSink *perfC2U44BaselineSink
	var candSink *perfC2U44CombinedSink
	switch arm {
	case "A":
		baseSink = &perfC2U44BaselineSink{p: p}
		raw, err := NewReceiverForTopics(testApp, token, baseSink, topics)
		if err != nil {
			t.Fatal(err)
		}
		h = perfTracked(raw)
	case "B":
		candSink = newPerfC2U44CombinedSink(p, perfC2U44MapScope(scopes), true, int32(round*10000+order*1000+cacheIndex*500+1))
		raw, err := NewReceiverForTopics(testApp, token, candSink, topics)
		if err != nil {
			t.Fatal(err)
		}
		h = perfTracked(raw)
	default:
		t.Fatalf("unknown arm %q", arm)
	}

	// Preseed the duplicate identities with the real receiver, excluded from
	// the measured window (identical for both arms and both cache modes).
	for _, s := range seeds {
		assertACK(t, h, http.StatusOK, s.identity.topic, s.identity.resource, s.identity.user, s.event)
	}
	expected := perfReceiptSet(t, ctx, p)
	if len(expected) != len(seeds) {
		t.Fatalf("seeded receipt count=%d want=%d", len(expected), len(seeds))
	}
	seedTimings := 0
	if baseSink != nil {
		seedTimings = len(baseSink.snapshot())
	} else {
		seedTimings = len(candSink.snapshotTimings())
	}

	// Independent observational monitor (separate connection, not the pool).
	monitorConn, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer monitorConn.Close(context.Background())
	monitorCtx, stopMonitor := context.WithCancel(ctx)
	defer stopMonitor()
	monitorDone := make(chan struct{})
	var waitSamples, waitingSamples, maxDBWaiters, maxPoolAcquired int
	go func() {
		defer close(monitorDone)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-monitorCtx.Done():
				return
			case <-ticker.C:
				var waiting int
				err := monitorConn.QueryRow(monitorCtx, `SELECT count(*)::int FROM pg_stat_activity
					WHERE datname=current_database() AND wait_event_type='Lock' AND wait_event='advisory'`).Scan(&waiting)
				if err != nil {
					if monitorCtx.Err() == nil {
						t.Errorf("advisory wait sampling: %v", err)
					}
					return
				}
				waitSamples++
				if waiting > 0 {
					waitingSamples++
				}
				maxDBWaiters = max(maxDBWaiters, waiting)
				maxPoolAcquired = max(maxPoolAcquired, int(p.DB.Stat().AcquiredConns()))
			}
		}
	}()

	before := p.DB.Stat()
	results, launchWall, drainWall := perfCommercialRun(t, ctx, h, requests, rate, 32)
	stopMonitor()
	<-monitorDone
	after := p.DB.Stat()

	var ack, newAck, duplicateAck, definiteReject, unknown, clientDrop, transport int
	reasons := make(map[string]int)
	var allLatency, ackLatency, duplicateLatency []time.Duration
	for i, result := range results {
		k := requests[i].identity
		duplicate := i%100 < duplicateTarget
		t.Logf("PERF-C2 U44 ab_request arm=%s cache=%s round=%d index=%d status=%d reason=%s stage=%s phases=%s latency=%s duplicate=%t identity=%+v",
			arm, cache, round, i, result.status, result.reason, result.stage, result.phases, result.latency, duplicate, k)
		switch result.status {
		case http.StatusOK:
			if result.reason != "committed" {
				t.Errorf("ACK without confirmed receipt: %q", result.reason)
			}
			if !duplicate && expected[k] {
				t.Errorf("new identity already persisted before ACK: %+v", k)
			}
			ack++
			ackLatency = append(ackLatency, result.latency)
			if duplicate {
				duplicateAck++
				duplicateLatency = append(duplicateLatency, result.latency)
			} else {
				newAck++
			}
			expected[k] = true
		case http.StatusServiceUnavailable:
			if result.reason == "persistence_unresolved" || result.reason == "" {
				unknown++
				reasons["persistence_unresolved"]++
			} else {
				definiteReject++
				reasons[result.reason]++
			}
		case http.StatusBadRequest, http.StatusForbidden:
			definiteReject++
			reasons[result.reason]++
		case -1:
			clientDrop++
			reasons["client_drop"]++
		case -2:
			transport++
			unknown++
			reasons["transport_unresolved"]++
		default:
			t.Errorf("unexpected HTTP status %d", result.status)
		}
		if result.status > 0 {
			allLatency = append(allLatency, result.latency)
		}
	}
	if len(allLatency) == 0 || ack == 0 || ack+definiteReject+unknown+clientDrop != len(requests) {
		t.Fatalf("invalid load accounting ack=%d reject=%d unknown=%d drop=%d", ack, definiteReject, unknown, clientDrop)
	}

	// Fenced readback: presence is event evidence, never attempt commit proof.
	// Original UNKNOWN results keep their classification and never become ACK.
	actual := perfFencedReceiptSet(t, p)
	var unknownPresent, unknownAbsent int
	for i, result := range results {
		if result.status != -2 && !(result.status == http.StatusServiceUnavailable && (result.reason == "persistence_unresolved" || result.reason == "")) {
			continue
		}
		k := requests[i].identity
		state := "absent_at_fence"
		switch {
		case expected[k]:
			state = "already_expected"
		case actual[k]:
			state = "present_without_ack"
			unknownPresent++
			expected[k] = true
		default:
			unknownAbsent++
		}
		t.Logf("PERF-C2 U44 ab_unknown arm=%s cache=%s round=%d index=%d status=%d reason=%s stage=%s failure=%s phases=%s readback=%s",
			arm, cache, round, i, result.status, result.reason, result.stage, result.failure, result.phases, state)
	}
	for i, result := range results {
		// A pre-seeded duplicate identity already has a receipt before the
		// measured window; only a new identity must stay absent after a
		// confirmed precommit rejection.
		if result.reason == "precommit_budget" && i%100 >= duplicateTarget && actual[requests[i].identity] {
			t.Errorf("precommit rejection persisted a new receipt: index=%d", i)
		}
	}
	perfAssertReceiptSet(t, ctx, p, expected)
	assertCount(t, ctx, p, len(expected), "SELECT count(*) FROM app.meli_notification_inbox")
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox i
		JOIN app.meli_store_connections s ON s.id=i.store_id
		WHERE i.owner_user_id<>s.owner_user_id OR i.parent_seller_id<>s.seller_id
		   OR NOT EXISTS (SELECT 1 FROM jsonb_array_elements(s.marketplaces) m WHERE m->>'user_id'=i.notification_user_id)`)
	assertCount(t, ctx, p, 0, `WITH receipts AS (
		SELECT store_id,owner_user_id,parent_seller_id,application_id,topic,resource_id,count(*) AS generations
		FROM app.meli_notification_inbox GROUP BY 1,2,3,4,5,6
	)
	SELECT count(*) FROM receipts r FULL JOIN app.meli_notification_jobs j
	USING(store_id,owner_user_id,parent_seller_id,application_id,topic,resource_id)
	WHERE r.generations IS DISTINCT FROM j.generation`)

	// Per-request phase timings from the measured window only.
	var timings []perfC2U44RequestTiming
	if baseSink != nil {
		all := baseSink.snapshot()
		if len(all) >= seedTimings {
			timings = all[seedTimings:]
		}
	} else {
		all := candSink.snapshotTimings()
		if len(all) >= seedTimings {
			timings = all[seedTimings:]
		}
	}
	var acquireT, admissionT, receiptT, commitT, gateT, credentialT []time.Duration
	explicitTimings := candSink != nil
	for _, tm := range timings {
		if explicitTimings || tm.Acquire > 0 {
			acquireT = append(acquireT, tm.Acquire)
		}
		if explicitTimings || tm.Admission > 0 {
			admissionT = append(admissionT, tm.Admission)
		}
		if explicitTimings || tm.ReceiptSQL > 0 {
			receiptT = append(receiptT, tm.ReceiptSQL)
		}
		if explicitTimings || tm.Commit > 0 {
			commitT = append(commitT, tm.Commit)
		}
		if explicitTimings {
			gateT = append(gateT, tm.GateWait)
			credentialT = append(credentialT, tm.Credential)
		}
	}

	credSummary := "NA"
	serverTerminations, confirmedRollbacks, unconfirmedRollbacks := 0, 0, 0
	peakActiveText, peakWaitingText := "NA", "NA"
	if candSink != nil {
		serverTerminations = int(candSink.serverTerminations.Load())
		confirmedRollbacks = int(candSink.busyRollbacks.Load() + candSink.budgetRollbacks.Load() + candSink.serverRollbacks.Load())
		unconfirmedRollbacks = int(candSink.unconfirmedRollbacks.Load())
		peakActiveText = fmt.Sprint(candSink.peakActive.Load())
		peakWaitingText = fmt.Sprint(candSink.peakWaiting.Load())
		verifier := newPerfC2U44Verifier(t, ctx, p)
		defer verifier.close(context.Background())
		ledger := candSink.snapshotLedger()
		var credCommitted, credRollbackAbsent, credUnknownPresent, credUnknownAbsent, credUnknownInflight, credNoTransaction, credNew, credDup int
		var firstCommitted *perfC2U44AttemptRecord
		for i := range ledger {
			rec := ledger[i]
			state := verifier.readAttempt(t, ctx, rec.Attempt, rec.Identity, rec.Epoch)
			class := perfC2U44CredentialEvidenceClass(rec.Kind, rec.CredentialOutcome, state)
			switch class {
			case "committed":
				credCommitted++
				if rec.CredentialOutcome == string(receiptNew) {
					credNew++
				} else if rec.CredentialOutcome == string(receiptDuplicate) {
					credDup++
				}
				if firstCommitted == nil {
					copy := rec
					firstCommitted = &copy
				}
			case "confirmed_rollback_absent":
				credRollbackAbsent++
			case "no_transaction_absent":
				credNoTransaction++
			case "unknown_present":
				credUnknownPresent++
			case "unknown_absent":
				credUnknownAbsent++
			case "unknown_inflight":
				credUnknownInflight++
			default:
				t.Errorf("invalid attempt evidence attempt=%d kind=%s credential=%s class=%s", rec.Attempt, rec.Kind, state, class)
			}
			t.Logf("PERF-C2 U44 ab_attempt arm=%s cache=%s round=%d attempt=%d kind=%s outcome=%s credential=%s identity=%+v epoch=%d class=%s",
				arm, cache, round, rec.Attempt, rec.Kind, rec.Outcome, state, rec.Identity, rec.Epoch, class)
		}
		if firstCommitted != nil {
			wrong := firstCommitted.Identity
			wrong.owner = testOwnerB
			if verifier.readAttempt(t, ctx, firstCommitted.Attempt, wrong, 1) != "absent_unknown" ||
				verifier.readAttempt(t, ctx, firstCommitted.Attempt, firstCommitted.Identity, 2) != "absent_unknown" ||
				verifier.readAttempt(t, ctx, firstCommitted.Attempt+1000000, firstCommitted.Identity, 1) != "absent_unknown" {
				t.Error("credential crossed owner, epoch, or attempt identity")
			}
		}
		if candSink.commitOK.Load() != int64(len(seeds)+ack) {
			t.Errorf("commit evidence mismatch commitOK=%d seeds=%d ack=%d", candSink.commitOK.Load(), len(seeds), ack)
		}
		// A budget rejection after the credential INSERT rolls the whole
		// transaction back; the per-attempt ledger check above requires that
		// rolled-back attempt to be absent. Only a shortfall is invalid.
		if candSink.credentialInserted.Load() < candSink.commitOK.Load()+candSink.commitErrors.Load() {
			t.Errorf("credential accounting shortfall inserted=%d commitOK=%d commitErr=%d",
				candSink.credentialInserted.Load(), candSink.commitOK.Load(), candSink.commitErrors.Load())
		}
		if credUnknownPresent == 0 && credUnknownAbsent == 0 && credUnknownInflight == 0 && (credNew != len(seeds)+newAck || credDup != duplicateAck) {
			t.Errorf("credential outcome conservation mismatch new=%d want=%d dup=%d want=%d", credNew, len(seeds)+newAck, credDup, duplicateAck)
		}
		if credUnknownInflight == 0 {
			assertCount(t, ctx, p, credCommitted+credUnknownPresent, "SELECT count(*) FROM public.perf_c2_u44_attempt")
		}
		candSink.assertEvidence(t, fmt.Sprintf("ab_%s_%s_round%d", arm, cache, round))
		credSummary = fmt.Sprintf("committed=%d confirmed_rollback_absent=%d unknown_present=%d unknown_absent=%d unknown_inflight=%d no_transaction_absent=%d", credCommitted, credRollbackAbsent, credUnknownPresent, credUnknownAbsent, credUnknownInflight, credNoTransaction)
	}

	poolWaitDelta := after.AcquireDuration() - before.AcquireDuration()
	t.Logf("PERF-C2 U44 ab_run case=%s arm=%s cache=%s round=%d order=%d head=%s runner=%q go=%s pg=%q pool_max=%d seed=%d requests=%d sent=%d ack=%d new_ack=%d duplicate_ack=%d definite_reject=%d unknown=%d unknown_present_without_ack=%d unknown_absent_at_fence=%d transport_unresolved=%d client_drop=%d reasons=%v ack_latency=(%s) duplicate_latency=(%s) all_latency=(%s) pool_acquire_count_delta=%d pool_acquire_wait_delta=%s pool_empty_acquire_delta=%d pool_acquire_p50=%s pool_acquire_p95=%s gate_wait_p50=%s gate_wait_p95=%s admission_p50=%s admission_p95=%s receipt_sql_p50=%s receipt_sql_p95=%s credential_p50=%s commit_p50=%s commit_p95=%s server_terminations=%d confirmed_rollbacks=%d unconfirmed_rollbacks=%d credential_verified=[%s] peak_active=%s peak_waiting=%s peak_db_advisory_waiters=%d peak_pool_acquired=%d wait_samples=%d waiting_samples=%d launch_wall=%s drain_wall=%s",
		name, arm, cache, round, order, head, runner, runtime.Version(), pgVersion, p.DB.Config().MaxConns, seed,
		len(requests), len(requests)-clientDrop, ack, newAck, duplicateAck, definiteReject, unknown,
		unknownPresent, unknownAbsent, transport, clientDrop, reasons,
		perfLatency(ackLatency), perfLatency(duplicateLatency), perfLatency(allLatency),
		after.AcquireCount()-before.AcquireCount(), poolWaitDelta, after.EmptyAcquireCount()-before.EmptyAcquireCount(),
		perfC2U44Quantile(acquireT, 50), perfC2U44Quantile(acquireT, 95),
		perfC2U44Quantile(gateT, 50), perfC2U44Quantile(gateT, 95),
		perfC2U44Quantile(admissionT, 50), perfC2U44Quantile(admissionT, 95),
		perfC2U44Quantile(receiptT, 50), perfC2U44Quantile(receiptT, 95),
		perfC2U44Quantile(credentialT, 50),
		perfC2U44Quantile(commitT, 50), perfC2U44Quantile(commitT, 95),
		serverTerminations, confirmedRollbacks, unconfirmedRollbacks, credSummary,
		peakActiveText, peakWaitingText, maxDBWaiters, maxPoolAcquired, waitSamples, waitingSamples, launchWall, drainWall)
	// Do not change the existing baseline's zero-UNKNOWN gate. The new
	// diagnostic A arm records the original failures; the B arm must not
	// claim exit with uncertainty or client-side load loss.
	if name == "open_r500" && (clientDrop != 0 || transport != 0 || (arm == "B" && unknown != 0)) {
		t.Errorf("U4.5 diagnostic gate arm=%s unknown=%d transport=%d client_drop=%d", arm, unknown, transport, clientDrop)
	}
}
