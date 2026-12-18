package notifications

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type perfF1GenerationKey struct {
	store, owner, parent, app, topic, resource string
}

func perfF1ResourceKey(k perfIdentity) perfF1GenerationKey {
	return perfF1GenerationKey{k.store, k.owner, k.parent, k.app, k.topic, k.resource}
}

// Diagnostic readback is bounded, independent of the measured pool and
// read-only with respect to business rows. No Worker runs in these cases.
// The admission fence makes the two reads consistent with earlier admission
// transactions; absence here does NOT prove what the original client knew.
func perfF1DiagnosticReadback(p PostgresInbox) (map[perfIdentity]bool, map[perfF1GenerationKey]int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)
	if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
		return nil, nil, err
	}
	receipts := make(map[perfIdentity]bool)
	counts := make(map[perfF1GenerationKey]int64)
	rows, err := tx.Query(ctx, `SELECT store_id::text,owner_user_id::text,parent_seller_id,application_id,
		notification_user_id,topic,resource_id,event_key FROM app.meli_notification_inbox`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k perfIdentity
		if err := rows.Scan(&k.store, &k.owner, &k.parent, &k.app, &k.user, &k.topic, &k.resource, &k.key); err != nil {
			return nil, nil, err
		}
		if receipts[k] {
			return nil, nil, fmt.Errorf("duplicate exact receipt")
		}
		receipts[k] = true
		counts[perfF1ResourceKey(k)]++
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows.Close()
	jobs, err := tx.Query(ctx, `SELECT store_id::text,owner_user_id::text,parent_seller_id,application_id,
		topic,resource_id,generation FROM app.meli_notification_jobs`)
	if err != nil {
		return nil, nil, err
	}
	defer jobs.Close()
	generations := make(map[perfF1GenerationKey]int64)
	for jobs.Next() {
		var k perfF1GenerationKey
		var generation int64
		if err := jobs.Scan(&k.store, &k.owner, &k.parent, &k.app, &k.topic, &k.resource, &generation); err != nil {
			return nil, nil, err
		}
		if _, exists := generations[k]; exists || counts[k] != generation || generation < 1 {
			return nil, nil, fmt.Errorf("receipt/job generation mismatch")
		}
		generations[k] = generation
	}
	if err := jobs.Err(); err != nil {
		return nil, nil, err
	}
	if len(generations) != len(counts) {
		return nil, nil, fmt.Errorf("missing resource generation")
	}
	return receipts, generations, nil
}

// Separate deterministic controls distinguish pool/admission wait from a
// real COMMIT-phase delay. A deferred trigger delays COMMIT inside PG, not
// a WAL/device fault. The lost reply control is synthetic, not a wire fault.
// No retries, ACK upgrades or repair writes occur after original responses.
func TestPERFF1DiagnosticReproduction(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	perfSeedSevenStores(t, ctx, p)
	p = perfTracedPool(t, ctx, p)
	for _, tc := range []struct {
		name  string
		stage string
	}{
		{"control", ""},
		{"pool", "acquire"},
		{"admission_lock", "admission"},
		{"commit_delay", "commit"},
		{"lost_reply", "commit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			perfResetQueues(t, ctx, p)
			p.Observations = NewReceiptObservations()
			const resource = "3999999"
			event := "f1-diagnostic-" + tc.name
			k := perfEventIdentity("99000000-0000-4000-8000-000000000200", "99000000-0000-4000-8000-000000000100",
				"81000", "82000", testOrder, resource, event)
			var sink Sink = perfTrackedSink{p}
			release := func() {}
			defer func() { release() }()
			switch tc.name {
			case "pool":
				for i := int32(0); i < p.DB.Config().MaxConns; i++ {
					conn, err := p.DB.Acquire(ctx)
					if err != nil {
						t.Fatal(err)
					}
					prev := release
					release = func() {
						conn.Release()
						prev()
					}
				}
			case "admission_lock":
				conn, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
				if err != nil {
					t.Fatal(err)
				}
				tx, err := conn.Begin(ctx)
				if err != nil {
					conn.Close(ctx)
					t.Fatal(err)
				}
				release = func() {
					tx.Rollback(ctx)
					conn.Close(ctx)
				}
				if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
					t.Fatal(err)
				}
			case "commit_delay":
				mustExec(t, ctx, p, `CREATE FUNCTION public.perf_f1_commit_delay() RETURNS trigger LANGUAGE plpgsql AS $f1$
					BEGIN IF NEW.resource_id='3999999' THEN PERFORM pg_sleep(0.65); END IF; RETURN NEW; END; $f1$`)
				t.Cleanup(func() {
					mustExec(t, ctx, p, `DROP FUNCTION public.perf_f1_commit_delay()`)
				})
				mustExec(t, ctx, p, `CREATE CONSTRAINT TRIGGER perf_f1_commit_delay
					AFTER INSERT ON app.meli_notification_inbox DEFERRABLE INITIALLY DEFERRED
					FOR EACH ROW EXECUTE FUNCTION public.perf_f1_commit_delay()`)
				t.Cleanup(func() {
					mustExec(t, ctx, p, `DROP TRIGGER perf_f1_commit_delay ON app.meli_notification_inbox`)
				})
			case "lost_reply":
				sink = perfLostReplySink{p: p, persist: true}
			}
			h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
			if err != nil {
				t.Fatal(err)
			}
			before := p.DB.Stat()
			results, _, elapsed := perfCommercialRun(t, ctx, perfTracked(h), []perfCommercialRequest{{k, event}}, 0, 1)
			after := p.DB.Stat()
			release()
			release = func() {}
			got := results[0]
			actual, generations, err := perfF1DiagnosticReadback(p)
			if err != nil {
				t.Fatalf("case=%s readback_unresolved error_class=%s", tc.name, ackFailureClass(err))
			}
			state := "absent_at_fence"
			if actual[k] {
				state = "present_without_ack"
				if got.status == http.StatusOK {
					state = "confirmed"
				}
			}
			generation := generations[perfF1ResourceKey(k)]
			t.Logf("WH-PERF-F1 controlled case=%s status=%d reason=%s stage=%s error_class=%s phases=%s elapsed=%s readback=%s generation=%d pool_wait_delta=%s pool_empty_delta=%d",
				tc.name, got.status, got.reason, got.stage, got.failure, got.phases, elapsed, state, generation,
				after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount())
			if len(actual) > 1 || len(actual) == 1 && !actual[k] || actual[k] && generation != 1 || !actual[k] && generation != 0 {
				t.Fatal("unexpected receipt or generation")
			}
			if tc.name == "control" {
				if got.status != http.StatusOK || got.reason != "committed" || !actual[k] {
					t.Fatal("normal control failed")
				}
				return
			}
			if got.status != http.StatusServiceUnavailable || got.reason != "persistence_unresolved" || got.stage != tc.stage {
				t.Fatalf("unexpected controlled response: %+v expected_stage=%s", got, tc.stage)
			}
			if tc.name != "lost_reply" && got.failure != "deadline" && got.failure != "driver_timeout" && got.failure != "query_cancelled" {
				t.Fatalf("unexpected timeout class: %s", got.failure)
			}
			if (tc.name == "pool" || tc.name == "admission_lock") && actual[k] {
				t.Fatal("pre-commit blocker persisted receipt")
			}
			if tc.name == "lost_reply" && !actual[k] {
				t.Fatal("synthetic lost reply must retain committed receipt")
			}
			// For the delayed COMMIT either fenced outcome is admissible:
			// the original response is still 503, never a successful ACK.
		})
	}
	t.Log("WH-PERF-F1 controlled diagnostic complete; original ACK gate unchanged")
}
