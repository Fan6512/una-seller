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

// Controlled blockers prove that the tracer can distinguish the three
// contention domains. None of these transactions touches real data.
func TestNotificationPostgresPerformanceContention(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	perfSeedCommercial(t, ctx, p)
	for _, tc := range []struct {
		name  string
		stage string
	}{
		{"pool", "acquire"},
		{"admission_lock", "admission"},
		{"job_row_lock", "receipt_sql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			perfResetQueues(t, ctx, p)
			p.Observations = NewReceiptObservations()
			p = perfTracedPool(t, ctx, p)
			h := perfCommercialHandler(t, p)
			child, resource := 0, "3999999"
			if tc.name == "job_row_lock" {
				assertACK(t, h, http.StatusOK, testOrder, resource, "92000", "row-seed")
			}
			expected := perfReceiptSet(t, ctx, p)
			release := func() {}
			defer func() { release() }()
			switch tc.name {
			case "pool":
				// Exhaust only the test pool, not the observer or database.
				for i := int32(0); i < p.DB.Config().MaxConns; i++ {
					conn, err := p.DB.Acquire(ctx)
					if err != nil {
						release()
						t.Fatal(err)
					}
					prev := release
					release = func() {
						conn.Release()
						prev()
					}
				}
			default:
				// Hold the relevant lock in a separate transaction.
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
				if tc.name == "admission_lock" {
					err = lockAdmission(ctx, tx, pgx.QueryExecModeExec)
				} else {
					_, err = tx.Exec(ctx, "SELECT id FROM app.meli_notification_jobs WHERE resource_id=$1 FOR UPDATE", resource)
				}
				if err != nil {
					release()
					t.Fatal(err)
				}
			}
			event := "blocked-" + tc.name
			requests := []perfCommercialRequest{{perfCommercialIdentity(child, testOrder, resource, event), event}}
			results, _, wall := perfCommercialRun(t, ctx, h, requests, 0, 1)
			release()
			release = func() {}
			result := results[0]
			if result.status != http.StatusServiceUnavailable || result.reason != "persistence_unresolved" || result.stage != tc.stage {
				t.Fatalf("unexpected blocker result: %+v expected_stage=%s", result, tc.stage)
			}
			if result.failure != "deadline" && result.failure != "driver_timeout" && result.failure != "query_cancelled" {
				t.Fatalf("unexpected failure class: %s", result.failure)
			}
			if tc.name == "pool" {
				acquire, err := time.ParseDuration(strings.Split(strings.TrimPrefix(result.phases, "acquire="), ";")[0])
				if err != nil || acquire < 300*time.Millisecond || !strings.Contains(result.phases, "begin=N/A;admission=N/A;receipt_sql=N/A;commit=N/A") {
					t.Fatalf("failed acquisition timing incomplete: %s", result.phases)
				}
			}
			if actual := perfFencedReceiptSet(t, p); actual[requests[0].identity] {
				t.Fatal("controlled pre-commit blocker persisted a receipt")
			}
			perfAssertReceiptSet(t, ctx, p, expected)
			// Explicit retry occurs after the measurement and after the lock
			// is released. The original 503 remains a failure, never an ACK.
			assertACK(t, h, http.StatusOK, testOrder, resource, "92000", event)
			expected[requests[0].identity] = true
			perfAssertReceiptSet(t, ctx, p, expected)
			generation := 1
			if tc.name == "job_row_lock" {
				generation = 2
			}
			assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id=$1 AND generation=$2", resource, generation)
			t.Logf("WH-PERF-01A controlled_contention case=%s stage=%s error_class=%s phases=%s elapsed=%s absent_at_fence=PASS explicit_retry=PASS generation=%d",
				tc.name, result.stage, result.failure, result.phases, wall, generation)
		})
	}
}

type perfLostReplySink struct {
	p       PostgresInbox
	persist bool
}

func (s perfLostReplySink) Enqueue(ctx context.Context, event Event) error {
	return perfTrackEnqueue(ctx, event, s.loseReply)
}

func (s perfLostReplySink) loseReply(ctx context.Context, event Event) error {
	// Simulate an ambiguous response at the sink boundary, not a real
	// network COMMIT fault. One path commits; the other never starts SQL.
	if s.persist {
		if err := s.p.Enqueue(ctx, event); err != nil {
			return err
		}
	}
	return errors.New("synthetic lost persistence response")
}

func TestNotificationPostgresPerformanceReadback(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	perfSeedCommercial(t, ctx, p)
	for _, persist := range []bool{false, true} {
		t.Run(fmt.Sprintf("persist_%t", persist), func(t *testing.T) {
			ctx, p := testDatabase(t)
			perfResetQueues(t, ctx, p)
			p.Observations = NewReceiptObservations()
			event, resource := "lost-reply", "3999999"
			k := perfCommercialIdentity(0, testOrder, resource, event)
			h, err := NewReceiverForTopics(testApp, token, perfLostReplySink{p: p, persist: persist}, []string{testOrder})
			if err != nil {
				t.Fatal(err)
			}
			requests := []perfCommercialRequest{{k, event}}
			results, _, _ := perfCommercialRun(t, ctx, perfTracked(h), requests, 0, 1)
			if results[0].status != 503 || results[0].reason != "persistence_unresolved" {
				t.Fatalf("lost reply contract: %+v", results[0])
			}
			expected := make(map[perfIdentity]bool)
			summary := perfCommercialReconcile(t, ctx, p, "lost_reply", requests, results, expected)
			if summary.uncertain != 1 || summary.requireConfirmed() == nil || results[0].status != 503 || summary.preexisting != 0 {
				t.Fatal("readback erased original uncertainty or HTTP status")
			}
			if persist && (summary.found != 1 || summary.absent != 0) || !persist && (summary.found != 0 || summary.absent != 1) {
				t.Fatalf("wrong readback classification: %+v", summary)
			}
			actual := perfFencedReceiptSet(t, p)
			want := 0
			if persist {
				want = 1
			}
			if actual[k] != persist || len(actual) != want {
				t.Fatal("fenced readback did not distinguish synthetic committed and absent outcomes")
			}
			// A later explicit redelivery of the same opaque identity must
			// either insert once or dedupe; it cannot advance twice.
			real := perfCommercialHandler(t, p)
			assertACK(t, real, http.StatusOK, testOrder, resource, "92000", event)
			perfAssertReceiptSet(t, ctx, p, map[perfIdentity]bool{k: true})
			assertACK(t, real, http.StatusOK, testOrder, resource, "92000", event)
			assertACK(t, real, http.StatusForbidden, testOrder, resource, "99999999", event)
			perfAssertReceiptSet(t, ctx, p, map[perfIdentity]bool{k: true})
			assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id=$1 AND generation=1", resource)
			t.Logf("WH-PERF-01A readback_contract synthetic_persist=%t original_http=503 fenced_state=PASS replay_idempotent=PASS original_gate=FAIL_AS_EXPECTED wrong_scope=PASS", persist)
		})
	}
}
