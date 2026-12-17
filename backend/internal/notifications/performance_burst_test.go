package notifications

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNotificationPostgresPerformanceBurst(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	perfSeedCommercial(t, ctx, p)
	for _, burst := range []int{16, 32, 64} {
		for _, tc := range []struct {
			name    string
			waiters int
			wait    time.Duration
		}{
			{"fail_fast", 0, 0},
			{"wait8_10ms", 8, 10 * time.Millisecond},
			{"wait16_25ms", 16, 25 * time.Millisecond},
			{"wait32_50ms", 32, 50 * time.Millisecond},
		} {
			name := fmt.Sprintf("burst%d_%s", burst, tc.name)
			t.Run(name, func(t *testing.T) {
				ctx, p := testDatabase(t)
				perfResetQueues(t, ctx, p)
				p.Observations = NewReceiptObservations()
				h := perfCommercialHandler(t, p)
				if tc.waiters > 0 {
					h = perfWaitGate(h, tc.waiters, tc.wait)
				}
				requests := make([]perfCommercialRequest, burst)
				for i := range requests {
					child := (i * 29) % perfCommercialChildren
					resource, event := fmt.Sprint(3000000+i), fmt.Sprintf("burst-%d", i)
					requests[i] = perfCommercialRequest{perfCommercialIdentity(child, testOrder, resource, event), event}
				}
				results, launch, drain := perfCommercialRun(t, ctx, h, requests, 0, burst)
				expected := make(map[perfIdentity]bool)
				perfCommercialCheck(t, ctx, p, name, requests, results, expected)
				assertCount(t, ctx, p, len(expected), "SELECT count(*) FROM app.meli_notification_jobs")
				assertCount(t, ctx, p, 0, `WITH r AS (
					SELECT store_id,owner_user_id,parent_seller_id,application_id,topic,resource_id,count(*) AS generations
					FROM app.meli_notification_inbox GROUP BY 1,2,3,4,5,6
				) SELECT count(*) FROM r FULL JOIN app.meli_notification_jobs j
				USING(store_id,owner_user_id,parent_seller_id,application_id,topic,resource_id)
				WHERE r.generations IS DISTINCT FROM j.generation`)
				var ack, rejected int
				var successful []time.Duration
				reasons := make(map[string]int)
				for _, result := range results {
					if result.status == http.StatusOK {
						ack++
						successful = append(successful, result.latency)
					} else if result.status == http.StatusServiceUnavailable {
						rejected++
						reasons[result.reason]++
					} else {
						t.Fatalf("unexpected burst result: %+v", result)
					}
				}
				t.Logf("WH-PERF-01A burst_result case=%s n=%d active_slots=8 waiters=%d max_wait=%s ack=%d rejected=%d reasons=%v launch_wall=%s drain_wall=%s successful_latency=(%s)",
					name, burst, tc.waiters, tc.wait, ack, rejected, reasons, launch, drain, perfLatency(successful))
			})
		}
	}
}

func TestNotificationPostgresPerformanceCommercialScope(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	perfSeedCommercial(t, ctx, p)
	p.Observations = NewReceiptObservations()
	h := perfCommercialHandler(t, p)
	expected := make(map[perfIdentity]bool)
	send := func(want, child int, topic, resource, event string) {
		t.Helper()
		k := perfCommercialIdentity(child, topic, resource, event)
		assertACK(t, h, want, topic, resource, k.user, event)
		if want == http.StatusOK {
			expected[k] = true
		}
		perfAssertReceiptSet(t, ctx, p, expected)
	}
	// Same resource and opaque ID in two tenants are independent receipts.
	send(200, 0, testOrder, "3999999", "same-event")
	send(200, 25, testOrder, "3999999", "same-event")
	send(200, 0, testOrder, "3999999", "same-event")
	assertCount(t, ctx, p, 2, "SELECT count(*) FROM app.meli_notification_jobs WHERE generation=1")

	// Create an ambiguous cross-owner mapping and fail closed. Restore
	// the original five child IDs, then test disconnected and unknown.
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET marketplaces='[{"user_id":"92000"}]' WHERE id=$1`, perfCommercialStore(5))
	send(403, 0, testOrder, "3999998", "ambiguous")
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET marketplaces=
		(SELECT jsonb_agg(jsonb_build_object('user_id',(92025+n)::text)) FROM generate_series(0,4) n)
		WHERE id=$1`, perfCommercialStore(5))
	mustExec(t, ctx, p, "UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1", perfCommercialStore(0))
	send(503, 0, testOrder, "3999998", "revoked")
	mustExec(t, ctx, p, "UPDATE app.meli_store_connections SET status='connected' WHERE id=$1", perfCommercialStore(0))
	send(200, 0, testOrder, "3999998", "restored")
	assertACK(t, h, 403, testOrder, "3999997", "99999999", "unknown")
	// Recognized but disabled, and unsupported topics, remain rejected.
	send(503, 0, "marketplace_items", "MLM3999997", "disabled")
	send(400, 0, "user_products", "3999997", "unsupported")
	perfAssertReceiptSet(t, ctx, p, expected)
	assertCount(t, ctx, p, 3, "SELECT count(*) FROM app.meli_notification_jobs WHERE generation=1")
	t.Log("WH-PERF-01A commercial_scope cross_owner=PASS duplicate=PASS ambiguous=PASS disconnected=PASS restored=PASS unknown=PASS disabled=PASS unsupported=PASS")
}

// Deterministic gate-only contract test, independent of PG timing. The
// fake handler returns 204, not a durable 200; no persistence is claimed.
func TestPerformanceWaitGateContract(t *testing.T) {
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	var wg sync.WaitGroup
	h := perfWaitGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) > ackBudget {
			t.Error("missing or extended entry deadline")
		}
		entered <- struct{}{}
		<-release
		w.WriteHeader(http.StatusNoContent)
	}), 1, 25*time.Millisecond)
	request := func(ctx context.Context) *http.Request {
		r := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(""))
		r.Header.Set(ingressHeader, token)
		return r.WithContext(ctx)
	}
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, request(context.Background()))
			if w.Code != http.StatusNoContent {
				t.Errorf("active request status=%d", w.Code)
			}
		})
	}
	defer func() {
		close(release)
		wg.Wait()
	}()
	for i := 0; i < 8; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("eight active requests did not enter")
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request(context.Background()))
	if w.Code != 503 || w.Header().Get("X-Perf-Reason") != "wait_timeout" {
		t.Fatalf("wait deadline did not reject: %d %s", w.Code, w.Header().Get("X-Perf-Reason"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w = httptest.NewRecorder()
	h.ServeHTTP(w, request(ctx))
	if w.Code != 503 || w.Header().Get("X-Perf-Reason") != "wait_cancelled" {
		t.Fatalf("cancelled waiter did not reject: %d %s", w.Code, w.Header().Get("X-Perf-Reason"))
	}
	// The cancelled waiter must release its reservation. Another waiter
	// reaches its own timeout rather than receiving wait_full.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, request(context.Background()))
	if w.Code != 503 || w.Header().Get("X-Perf-Reason") != "wait_timeout" {
		t.Fatal("waiting capacity leaked")
	}
	t.Log("WH-PERF-01A wait_gate active=8 deadline=PASS cancellation=PASS reservation_release=PASS")
}

// The reservation callback makes both ready branches deterministic without
// relying on the order in which Go select chooses ready cases.
func TestPerformanceWaitGateBoundaries(t *testing.T) {
	for _, expired := range []bool{false, true} {
		t.Run(fmt.Sprintf("expired_%t", expired), func(t *testing.T) {
			entered := make(chan struct{}, 9)
			activeRelease := make(chan struct{})
			reserved := make(chan struct{}, 1)
			resume := make(chan struct{})
			var wg sync.WaitGroup
			h := perfWaitGateObserved(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) > ackBudget {
					t.Error("invalid entry budget")
				}
				if r.Header.Get("X-Perf-Waiter") == "1" {
					want, ok := r.Context().Value(perfWaitDeadlineKey{}).(time.Time)
					if !ok || !deadline.Equal(want) {
						t.Error("waiting reset the original request budget")
					}
				}
				entered <- struct{}{}
				<-activeRelease
				w.WriteHeader(http.StatusNoContent)
			}), 1, 100*time.Millisecond, func() {
				reserved <- struct{}{}
				<-resume
			})
			req := func(ctx context.Context) *http.Request {
				r := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(""))
				r.Header.Set(ingressHeader, token)
				return r.WithContext(ctx)
			}
			activeDone := make(chan struct{}, 8)
			for i := 0; i < 8; i++ {
				wg.Go(func() {
					defer func() { activeDone <- struct{}{} }()
					h.ServeHTTP(httptest.NewRecorder(), req(context.Background()))
				})
			}
			var resumeClosed, releaseClosed bool
			defer func() {
				if !resumeClosed {
					close(resume)
				}
				if !releaseClosed {
					close(activeRelease)
				}
				wg.Wait()
			}()
			for i := 0; i < 8; i++ {
				select {
				case <-entered:
				case <-time.After(time.Second):
					t.Fatal("active slots not occupied")
				}
			}
			deadline := time.Now().Add(300 * time.Millisecond)
			ctx, cancel := context.WithDeadline(context.WithValue(context.Background(), perfWaitDeadlineKey{}, deadline), deadline)
			defer cancel()
			waiter := httptest.NewRecorder()
			waiterDone := make(chan struct{})
			wg.Go(func() {
				defer close(waiterDone)
				r := req(ctx)
				r.Header.Set("X-Perf-Waiter", "1")
				h.ServeHTTP(waiter, r)
			})
			select {
			case <-reserved:
			case <-time.After(time.Second):
				t.Fatal("waiting reservation not acquired")
			}
			full := httptest.NewRecorder()
			h.ServeHTTP(full, req(context.Background()))
			if full.Code != 503 || full.Header().Get("X-Perf-Reason") != "wait_full" {
				t.Fatalf("waiting area not bounded: %d", full.Code)
			}
			if expired {
				time.Sleep(120 * time.Millisecond)
			}
			close(activeRelease)
			releaseClosed = true
			// Both the active slot and expired timer are ready in the late case.
			select {
			case <-activeDone:
			case <-time.After(time.Second):
				t.Fatal("active slot did not release")
			}
			close(resume)
			resumeClosed = true
			select {
			case <-waiterDone:
			case <-time.After(time.Second):
				t.Fatal("waiting request stuck")
			}
			if expired {
				if waiter.Code != 503 || waiter.Header().Get("X-Perf-Reason") != "wait_timeout" {
					t.Fatalf("expired waiting request passed: %d %s", waiter.Code, waiter.Header().Get("X-Perf-Reason"))
				}
			} else if waiter.Code != 204 {
				t.Fatalf("live waiting request rejected: %d", waiter.Code)
			}
			wg.Wait()
			// Drain any successful waiter's observation before testing reuse.
			select {
			case <-entered:
			default:
			}
			reuse := httptest.NewRecorder()
			h.ServeHTTP(reuse, req(context.Background()))
			if reuse.Code != 204 {
				t.Fatal("active slot not reusable")
			}
			t.Logf("WH-PERF-01A wait_boundary expired=%t bounded=PASS budget=PASS reuse=PASS", expired)
		})
	}
}

type perfWaitDeadlineKey struct{}
