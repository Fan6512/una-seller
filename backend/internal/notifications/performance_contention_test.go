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
			if result.status != http.StatusServiceUnavailable || result.reason != "precommit_budget" || result.stage != tc.stage {
				t.Fatalf("unexpected blocker result: %+v expected_stage=%s", result, tc.stage)
			}
			if wall >= 500*time.Millisecond {
				t.Fatalf("bounded rejection exceeded the 500ms target: %s", wall)
			}
			if result.failure != "precommit_budget" {
				t.Fatalf("unexpected failure class: %s", result.failure)
			}
			if tc.name == "pool" {
				acquire, err := time.ParseDuration(strings.Split(strings.TrimPrefix(result.phases, "acquire="), ";")[0])
				if err != nil || acquire < ackBudget-legacyCommitReserve-legacyServerMargin || !strings.Contains(result.phases, "begin=N/A;admission=N/A;receipt_sql=N/A;commit=N/A") {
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

// A deterministic late arrival must survive the old worker's fenced finish.
// Record the actual claimed generation and authorized child in a committed
// projection, not just the existence of an earlier resource projection.
func TestNotificationPostgresPerformanceLateGeneration(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	perfSeedCommercial(t, ctx, p)
	p.Observations = NewReceiptObservations()
	mustExec(t, ctx, p, `CREATE TABLE public.wh_perf_generation (
		store_id text,owner_id text,parent_id text,child_id text,resource_id text,generation bigint,
		PRIMARY KEY(store_id,owner_id,parent_id,child_id,resource_id,generation))`)
	h := perfCommercialHandler(t, p)
	resource := "3999999"
	first := perfCommercialIdentity(0, testOrder, resource, "generation-first")
	late := perfCommercialIdentity(1, testOrder, resource, "generation-late")
	assertACK(t, h, 200, testOrder, resource, first.user, "generation-first")
	entered := make(chan Job, 1)
	release := make(chan struct{})
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	prepare := func(ctx context.Context, j Job) (VerifiedResource, error) {
		if j.generation == 1 {
			entered <- j
			select {
			case <-release:
			case <-ctx.Done():
				return VerifiedResource{}, ctx.Err()
			}
		}
		return VerifiedResource{Topic: j.Topic, ResourceID: j.ResourceID, SellerID: j.NotificationUserID,
			Apply: func(ctx context.Context, w LocalWriter) error {
				_, err := w.Exec(ctx, `INSERT INTO public.wh_perf_generation
					(store_id,owner_id,parent_id,child_id,resource_id,generation) VALUES($1,$2,$3,$4,$5,$6)`,
					j.StoreID, j.OwnerID, j.ParentSellerID, j.NotificationUserID, j.ResourceID, j.generation)
				return err
			}}, nil
	}
	worker := NewWorker(p, testApp, map[string]Prepare{testOrder: prepare})
	go func() { done <- worker.runOnce(workCtx) }()
	waited := false
	defer func() {
		cancel()
		if !waited {
			<-done
		}
	}()
	select {
	case j := <-entered:
		if j.generation != 1 || j.StoreID != first.store || j.OwnerID != first.owner || j.ParentSellerID != first.parent || j.NotificationUserID != first.user {
			t.Fatalf("wrong first claim: %+v", j)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not reach preparation barrier")
	}
	assertACK(t, h, 200, testOrder, resource, late.user, "generation-late")
	assertACK(t, h, 200, testOrder, resource, late.user, "generation-late")
	perfAssertReceiptSet(t, ctx, p, map[perfIdentity]bool{first: true, late: true})
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id=$1 AND generation=2 AND notification_user_id=$2 AND lease_token IS NOT NULL AND dead_at IS NULL", resource, late.user)
	close(release)
	err := <-done
	waited = true
	if err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM public.wh_perf_generation WHERE generation=1 AND child_id=$1", first.user)
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id=$1 AND generation=2 AND notification_user_id=$2 AND lease_token IS NULL AND dead_at IS NULL", resource, late.user)
	if err := worker.runOnce(ctx); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.meli_notification_jobs")
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM public.wh_perf_generation WHERE store_id=$1 AND owner_id=$2 AND parent_id=$3 AND child_id=$4 AND resource_id=$5 AND generation=1", first.store, first.owner, first.parent, first.user, resource)
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM public.wh_perf_generation WHERE store_id=$1 AND owner_id=$2 AND parent_id=$3 AND child_id=$4 AND resource_id=$5 AND generation=2", late.store, late.owner, late.parent, late.user, resource)
	assertCount(t, ctx, p, 2, "SELECT count(*) FROM public.wh_perf_generation")
	perfAssertReceiptSet(t, ctx, p, map[perfIdentity]bool{first: true, late: true})
	t.Log("WH-PERF-01A late_generation leased_v1=PASS late_v2=PASS duplicate=PASS pending_v2=PASS committed_v2=PASS exact_child=PASS")
}
