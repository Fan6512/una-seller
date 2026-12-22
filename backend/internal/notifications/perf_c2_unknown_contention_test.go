package notifications

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Isolated candidate only. A confirmed non-acquisition is not a capacity
// rejection or a COMMIT result. Every error after acquiring the guard remains
// subject to the existing persistence-unknown classification.
var errC2GuardBusy = errors.New("test-only admission guard busy")

type perfC2TrySink struct{ p PostgresInbox }

func (s perfC2TrySink) Enqueue(ctx context.Context, e Event) error {
	err := perfTrackEnqueue(ctx, e, s.enqueue)
	if errors.Is(err, errC2GuardBusy) {
		if w, ok := ctx.Value(perfReasonKey{}).(*perfReasonWriter); ok {
			w.reason = "guard_busy"
		}
	}
	return err
}

func (s perfC2TrySink) enqueue(ctx context.Context, e Event) error {
	conn, err := s.p.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var synchronous string
	var acquired bool
	err = tx.QueryRow(ctx, `SELECT set_config('synchronous_commit','on',true),
		pg_try_advisory_xact_lock($1)`, pgx.QueryExecModeExec, int64(queueAdmissionLock)).Scan(&synchronous, &acquired)
	if err != nil {
		return err
	}
	if synchronous != "on" {
		return errors.New("test candidate did not establish synchronous commit")
	}
	if !acquired {
		// Require explicit rollback before claiming a definite busy result.
		if err := tx.Rollback(ctx); err != nil {
			return err
		}
		return errC2GuardBusy
	}
	if _, err := enqueueReceiptOutcome(ctx, tx, e, "webhook", webhookReceiptSQL, pgx.QueryExecModeExec); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Force the real PostgreSQL COMMIT to wait inside an initially deferred
// constraint trigger. The independent lock holder also observes the barrier,
// so followers are offered only after the first transaction has entered
// COMMIT while holding the original global admission lock. The trigger and
// all rows are synthetic, and testDatabase enforces the local test DB guard.
func perfC2UnknownCommitContention(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
		hold time.Duration
	}{
		{"blocking_short", "blocking", 80 * time.Millisecond},
		{"try_short", "try", 80 * time.Millisecond},
		{"blocking_deadline", "blocking", 600 * time.Millisecond},
		{"try_deadline", "try", 600 * time.Millisecond},
		{"bounded_short", "bounded", 80 * time.Millisecond},
		{"bounded_deadline", "bounded", 600 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			seedStores(t, ctx, p)
			p = perfTracedPool(t, ctx, p)
			defer cleanStores(t, ctx, p)
			const resource = "49999201"
			const blockerKey int64 = -141038990001
			mustExec(t, ctx, p, `CREATE FUNCTION public.perf_c2_commit_gate() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					PERFORM pg_advisory_xact_lock(-141038990001::bigint);
					RETURN NEW;
				END; $$`)
			defer mustExec(t, ctx, p, "DROP FUNCTION public.perf_c2_commit_gate()")
			mustExec(t, ctx, p, `CREATE CONSTRAINT TRIGGER perf_c2_commit_gate
				AFTER INSERT ON app.meli_notification_inbox
				DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
				WHEN (NEW.resource_id='49999201')
				EXECUTE FUNCTION public.perf_c2_commit_gate()`)
			defer mustExec(t, ctx, p, "DROP TRIGGER perf_c2_commit_gate ON app.meli_notification_inbox")

			p.Observations = NewReceiptObservations()
			var sink Sink = perfTrackedSink{p}
			var bounded *perfC2BoundedSink
			switch tc.mode {
			case "try":
				sink = perfC2TrySink{p}
			case "bounded":
				bounded = newPerfC2BoundedSink(p)
				sink = bounded
			}
			h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder, testShipment})
			if err != nil {
				t.Fatal(err)
			}
			h = perfTracked(h)
			initial := perfReceiptSet(t, ctx, p)
			requests := make([]perfCommercialRequest, 8)
			requests[0] = perfCommercialRequest{
				perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, resource, "c2-commit-first"),
				"c2-commit-first",
			}
			for i := 1; i < len(requests); i++ {
				store, owner, parent, child := testStoreA, testOwnerA, testParentA, testChildA
				if i%2 == 1 {
					store, owner, parent, child = testStoreB, testOwnerB, testParentB, testChildB
				}
				event := fmt.Sprintf("c2-commit-follower-%d", i)
				requests[i] = perfCommercialRequest{
					perfEventIdentity(store, owner, parent, child, testShipment, fmt.Sprint(49999201+i), event),
					event,
				}
			}

			// One independent observer, as in the existing traffic baseline.
			// No extra admission connections, slots, or ACK budget.
			holder, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Close(context.Background())
			tx, err := holder.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", blockerKey); err != nil {
				t.Fatal(err)
			}
			pid := int32(holder.PgConn().PID())
			first := make(chan perfCommercialResult, 1)
			go func() {
				results, _, _ := perfCommercialRun(t, ctx, h, requests[:1], 0, 1)
				first <- results[0]
			}()
			// Always drain the first handler, even if barrier observation fails.
			firstRead := false
			defer func() {
				_ = tx.Rollback(context.Background())
				if !firstRead {
					<-first
				}
			}()
			barrierCtx, cancel := context.WithTimeout(ctx, ackBudget)
			defer cancel()
			for {
				var waiting bool
				err := tx.QueryRow(barrierCtx, `SELECT EXISTS (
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
			t.Logf("C2 U4 real_commit_barrier case=%s hold=%s pool_max=%d ack_budget=%s receiver_slots=8 offered=8",
				tc.name, tc.hold, p.DB.Config().MaxConns, ackBudget)

			released := make(chan error, 1)
			go func() {
				time.Sleep(tc.hold)
				cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
				defer stop()
				released <- tx.Rollback(cleanup)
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
			summary := perfCommercialReconcile(t, ctx, p, "c2_"+tc.name, requests, results, initial)
			var ack, busy, budget, other503 int
			var busyA, busyB int
			for i, result := range results {
				t.Logf("C2 U4 request case=%s index=%d status=%d reason=%s stage=%s error=%s phases=%s latency=%s",
					tc.name, i, result.status, result.reason, result.stage, result.failure, result.phases, result.latency)
				switch result.status {
				case http.StatusOK:
					ack++
				case http.StatusServiceUnavailable:
					if result.reason == "guard_busy" {
						busy++
						if requests[i].identity.store == testStoreA {
							busyA++
						} else {
							busyB++
						}
					} else if result.reason == "precommit_budget" && (tc.mode == "blocking" || bounded != nil) {
						// A confirmed pre-COMMIT rejection is distinct from UNKNOWN.
						if i == 0 || result.stage == "commit" || !strings.Contains(result.phases, "commit=N/A") {
							t.Fatalf("budget rejection must be a follower without COMMIT: %+v", result)
						}
						budget++
					} else if result.reason != "persistence_unresolved" {
						other503++
					}
				default:
					t.Errorf("unexpected request result: %+v", result)
				}
			}
			deadline := tc.hold > ackBudget
			if deadline {
				if firstResult.status != 503 || firstResult.reason != "persistence_unresolved" || firstResult.stage != "commit" ||
					summary.requireConfirmed() == nil {
					t.Fatalf("real COMMIT fault must preserve original UNKNOWN: %+v", firstResult)
				}
			} else if firstResult.status != 200 || summary.requireConfirmed() != nil {
				t.Fatalf("short control failed: first=%+v summary=%+v", firstResult, summary)
			}
			if !deadline && tc.mode != "try" && ack != len(requests) {
				t.Fatalf("short blocking control did not preserve all ACKs: %d/%d", ack, len(requests))
			}
			if tc.mode == "try" && busy == 0 {
				t.Fatal("try-lock comparison did not observe guard contention")
			}
			if other503 != 0 {
				t.Fatalf("unexpected other rejection: %d", other503)
			}
			// The current legacy receiver now reserves COMMIT time, just as
			// the isolated bounded candidate does. Keep the original first
			// COMMIT fault UNKNOWN and require every follower to reject safely.
			if tc.mode == "blocking" && deadline && (summary.uncertain != 1 || budget != len(requests)-1 || ack != 0) {
				t.Fatalf("legacy long fault contract: ack=%d budget=%d unknown=%d", ack, budget, summary.uncertain)
			}
			if bounded != nil {
				bounded.assertEvidence(t, tc.name)
				if bounded.peakWaiting.Load() < 2 {
					t.Fatal("bounded comparison did not observe concurrent waiters")
				}
				if deadline && (summary.uncertain != 1 || budget != 7 || ack != 0 || bounded.commitStarted.Load() != 1) {
					t.Fatalf("bounded long fault contract: ack=%d budget=%d unknown=%d commits=%d", ack, budget, summary.uncertain, bounded.commitStarted.Load())
				}
				if !deadline && (budget != 0 || bounded.commitStarted.Load() != 8) {
					t.Fatal("bounded short control lost an ACK or commit")
				}
				t.Logf("C2 U42 result case=%s ack=%d budget_rejected=%d unknown=%d", tc.name, ack, budget, summary.uncertain)
			}
			// Conservation includes any receipt found after an original 503;
			// it is not counted as an ACK. Distinct synthetic resources must
			// each have exactly one matching generation if present.
			for _, req := range requests {
				k := req.identity
				want := 0
				if initial[k] {
					want = 1
				}
				assertCount(t, ctx, p, want, `SELECT count(*) FROM app.meli_notification_jobs
					WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4
					AND notification_user_id=$5 AND topic=$6 AND resource_id=$7 AND generation=1`,
					k.store, k.owner, k.parent, k.app, k.user, k.topic, k.resource)
				assertCount(t, ctx, p, want, "SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND resource_id=$2", k.store, k.resource)
			}
			t.Logf("C2 U4 comparison case=%s ack=%d guard_busy=%d budget_rejected=%d busy_store_a=%d busy_store_b=%d other_503=%d original_unknown=%d found=%d absent=%d original_gate_pass=%t",
				tc.name, ack, busy, budget, busyA, busyB, other503, summary.uncertain, summary.found, summary.absent, summary.requireConfirmed() == nil)
		})
	}
}
