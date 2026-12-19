package notifications

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
)

func perfRequireIsolation(t *testing.T) {
	t.Helper()
	if os.Getenv("WH_PERF_01A") != "1" {
		t.Skip("explicit isolated WH_PERF_01A=1 required")
	}
	if os.Getenv("TEST_DATABASE_URL") == "" || os.Getenv("TEST_RESTART_PHASE") != "" {
		t.Fatal("performance experiment requires a fresh isolated TEST_DATABASE_URL")
	}
}

// These identifiers are synthetic. The mapping cardinality, not the observed
// production IDs or topic proportions, is modeled.
func perfSeedSevenStores(t *testing.T, ctx context.Context, p PostgresInbox) {
	t.Helper()
	if err := migrations.Apply(ctx, p.DB); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		owner := fmt.Sprintf("99000000-0000-4000-8000-%012d", 100+i)
		store := fmt.Sprintf("99000000-0000-4000-8000-%012d", 200+i)
		mustExec(t, ctx, p, "INSERT INTO app.users(id) VALUES($1)", owner)
		mustExec(t, ctx, p, `INSERT INTO app.meli_store_connections
			(id,owner_user_id,seller_id,marketplaces,marketplaces_status,
			 access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at)
			VALUES($1,$2,$3,(SELECT jsonb_agg(jsonb_build_object('user_id',($4::int+n)::text))
			FROM generate_series(0,4) n),'verified',decode('aa','hex'),decode('aa','hex'),now()+interval '1 hour')`,
			store, owner, fmt.Sprint(81000+i), 82000+i*5)
	}
	assertCount(t, ctx, p, 7, "SELECT count(*) FROM app.meli_store_connections")
	assertCount(t, ctx, p, 35, "SELECT sum(jsonb_array_length(marketplaces))::int FROM app.meli_store_connections")
}

// Only called after testDatabase's fresh dedicated-database guards; no
// CASCADE, production connection, real credentials or platform client.
func perfResetQueues(t *testing.T, ctx context.Context, p PostgresInbox) {
	t.Helper()
	mustExec(t, ctx, p, "TRUNCATE app.meli_notification_inbox, app.meli_notification_jobs")
}

func TestNotificationPostgresPerformanceTraffic(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	perfSeedSevenStores(t, ctx, p)
	topics := []string{testOrder, testShipment, "marketplace_claims"}
	type load struct {
		name        string
		rate        int
		concurrency int
		duplicate   int
	}
	cases := []load{
		{"closed_c1", 0, 1, 0},
		{"closed_c6", 0, 6, 0},
		{"closed_c8", 0, 8, 0},
		{"closed_c16", 0, 16, 0},
		{"closed_c32", 0, 32, 0},
		{"open_r10", 10, 32, 0},
		{"open_r50", 50, 32, 0},
		{"open_r100", 100, 32, 0},
		{"open_r500", 500, 32, 0},
		{"open_r100_d50", 100, 32, 50},
		{"open_r100_d90", 100, 32, 90},
		{"open_r100_no_monitor", 100, 32, 0},
		{"open_r100_traced", 100, 32, 0},
	}
	if os.Getenv("WH_PERF_R500_DIAGNOSTIC") == "1" {
		cases = append(cases, load{"open_r500_traced", 500, 32, 0})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := p
			traced := tc.name == "open_r100_traced" || tc.name == "open_r500_traced"
			if traced {
				// Separate pool, identical configuration; original baseline
				// cases retain their uninstrumented pool and load parameters.
				// This is the last case; close the old pool rather than
				// retaining extra idle connections during the comparison.
				p = perfTracedPool(t, ctx, p)
				t.Log("C2 UNKNOWN trace comparison: new pool, original limits, 100 rps, 32 client slots, same receiver; cold-pool/order effects not isolated")
			}
			perfResetQueues(t, ctx, p)
			p.Observations = NewReceiptObservations()
			h, err := NewReceiverForTopics(testApp, token, perfTrackedSink{p}, topics)
			if err != nil {
				t.Fatal(err)
			}
			h = perfTracked(h)
			expected := make(map[perfIdentity]bool)
			identity := func(child int, topic, resource, event string) perfIdentity {
				store := child / 5
				return perfEventIdentity(fmt.Sprintf("99000000-0000-4000-8000-%012d", 200+store), fmt.Sprintf("99000000-0000-4000-8000-%012d", 100+store), fmt.Sprint(81000+store), fmt.Sprint(82000+child), topic, resource, event)
			}
			// Preseed duplicate identities with the real receiver, excluded
			// from the measured window. Each topic/child has its own key.
			seeded := 0
			if tc.duplicate != 0 {
				for child := 0; child < 35; child++ {
					for _, topic := range topics {
						assertACK(t, h, 200, topic, "999", fmt.Sprint(82000+child), "perf-retry")
						expected[identity(child, topic, "999", "perf-retry")] = true
						seeded++
					}
				}
			}
			var beforeGeneration int
			if err := p.DB.QueryRow(ctx, "SELECT coalesce(sum(generation),0)::int FROM app.meli_notification_jobs").Scan(&beforeGeneration); err != nil {
				t.Fatal(err)
			}
			// Server-side evidence survives a lost client response. Only the
			// traced comparison uses this additional per-request observer.
			var serverTrace sync.Map
			if traced {
				inner := h
				h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					inner.ServeHTTP(w, r)
					serverTrace.Store(r.Header.Get("X-Perf-Request"), [4]string{
						w.Header().Get("X-Perf-Stage"), w.Header().Get("X-Perf-Error"),
						w.Header().Get("X-Perf-Phases"), w.Header().Get("X-Perf-Backend"),
					})
				})
			}
			server := httptest.NewServer(h)
			defer server.Close()
			client := server.Client()
			client.Timeout = 2 * time.Second
			n := 192
			if tc.rate > 0 {
				n = tc.rate * 2
			}
			type sample struct {
				status                          int
				duplicate                       bool
				latency                         time.Duration
				lag                             time.Duration
				identity                        perfIdentity
				reason                          string
				stage, failure, phases, backend string
			}
			results := make([]sample, n)
			slots := make(chan struct{}, tc.concurrency)
			var wg sync.WaitGroup
			var inflight, peak atomic.Int64
			// Sample advisory waiters through a separate connection, not the
			// measured pool. Sampling is observational and may miss short waits.
			monitor, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer monitor.Close(ctx)
			monitorCtx, stopMonitor := context.WithCancel(ctx)
			defer stopMonitor()
			monitorDone := make(chan struct{})
			var waitSamples, waitingSamples, maxWaiters int
			go func() {
				defer close(monitorDone)
				if tc.name == "open_r100_no_monitor" {
					return
				}
				ticker := time.NewTicker(5 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-monitorCtx.Done():
						return
					case <-ticker.C:
						var waiting int
						err := monitor.QueryRow(monitorCtx, `SELECT count(*)::int FROM pg_stat_activity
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
						maxWaiters = max(maxWaiters, waiting)
					}
				}
			}()
			before := p.DB.Stat()
			start := time.Now()
			for i := 0; i < n; i++ {
				scheduled := time.Now()
				if tc.rate > 0 {
					scheduled = start.Add(time.Duration(i) * time.Second / time.Duration(tc.rate))
					if wait := time.Until(scheduled); wait > 0 {
						time.Sleep(wait)
					}
					select {
					case slots <- struct{}{}:
					default:
						results[i].status = -1 // client-side offered-load drop
						continue
					}
				} else {
					slots <- struct{}{}
					scheduled = time.Now()
				}
				wg.Go(func() {
					defer func() { <-slots }()
					active := inflight.Add(1)
					defer inflight.Add(-1)
					for old := peak.Load(); active > old && !peak.CompareAndSwap(old, active); old = peak.Load() {
					}
					child := i % 35
					topic := topics[(i/35)%len(topics)]
					resource := fmt.Sprint(3000000 + i)
					event := fmt.Sprintf("perf-%d", i)
					duplicate := i%100 < tc.duplicate
					if duplicate {
						resource, event = "999", "perf-retry"
					}
					req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+Path,
						strings.NewReader(eventBody(topic, resource, fmt.Sprint(82000+child), event)))
					if err != nil {
						t.Error(err)
						return
					}
					req.Header.Set(ingressHeader, token)
					if traced {
						req.Header.Set("X-Perf-Request", fmt.Sprint(i))
					}
					began := time.Now()
					resp, err := client.Do(req)
					if err != nil {
						results[i] = sample{status: -2, latency: time.Since(began), lag: began.Sub(scheduled), reason: "transport_unresolved", identity: identity(child, topic, resource, event), duplicate: duplicate}
						return
					}
					resp.Body.Close()
					results[i] = sample{status: resp.StatusCode, duplicate: duplicate, latency: time.Since(began), lag: began.Sub(scheduled), identity: identity(child, topic, resource, event), reason: resp.Header.Get("X-Perf-Reason"),
						stage: resp.Header.Get("X-Perf-Stage"), failure: resp.Header.Get("X-Perf-Error"), phases: resp.Header.Get("X-Perf-Phases"), backend: resp.Header.Get("X-Perf-Backend")}
				})
			}
			launchWall := time.Since(start)
			wg.Wait()
			wall := time.Since(start)
			stopMonitor()
			<-monitorDone
			after := p.DB.Stat()
			var ok, rejected, dropped, transport, unresolved, newCount, duplicateCount int
			var latencies, lags, newLatency, duplicateLatency, rejectedLatency []time.Duration
			reasons := make(map[string]int)
			for _, result := range results {
				switch result.status {
				case -1:
					dropped++
					continue
				case -2:
					transport++
					continue
				case 200:
					ok++
					if result.reason != "committed" {
						t.Errorf("HTTP200 without commit evidence: %s", result.reason)
					}
					expected[result.identity] = true
					if result.duplicate {
						duplicateCount++
						duplicateLatency = append(duplicateLatency, result.latency)
					} else {
						newCount++
						newLatency = append(newLatency, result.latency)
					}
				case 503:
					rejected++
					reasons[result.reason]++
					rejectedLatency = append(rejectedLatency, result.latency)
					if result.reason == "persistence_unresolved" {
						unresolved++
					}
				default:
					t.Errorf("unexpected status %d", result.status)
				}
				latencies = append(latencies, result.latency)
				lags = append(lags, result.lag)
			}
			if len(latencies) == 0 || ok == 0 || ok+rejected+dropped+transport != n {
				t.Fatalf("invalid load accounting ok=%d rejected=%d dropped=%d n=%d", ok, rejected, dropped, n)
			}
			t.Logf("WH-PERF-01A traffic_accounting case=%s scheduled=%d sent=%d transport_unresolved=%d persistence_unresolved=%d client_drop=%d peak_client_inflight=%d launch_wall=%s drain_wall=%s rejected_reasons=%v", tc.name, n, n-dropped, transport, unresolved, dropped, peak.Load(), launchWall, wall, reasons)
			t.Logf("WH-PERF-01A traffic_latency case=%s new=(%s) duplicate=(%s) rejected=(%s)", tc.name, perfLatency(newLatency), perfLatency(duplicateLatency), perfLatency(rejectedLatency))
			if transport != 0 || unresolved != 0 {
				// No redelivery or repair. Close waits for the HTTP handlers.
				// The original UNKNOWN gate still fails even if a row is found.
				server.Close()
				for i, result := range results {
					if result.status != -2 && result.reason != "persistence_unresolved" {
						continue
					}
					if observed, ok := serverTrace.Load(fmt.Sprint(i)); ok {
						phases := observed.([4]string)
						result.stage, result.failure, result.phases, result.backend = phases[0], phases[1], phases[2], phases[3]
						results[i] = result
					}
					if !traced {
						result.stage, result.phases, result.backend = "untraced", "", ""
					}
					t.Logf("C2 UNKNOWN original case=%s request=%d status=%d reason=%s stage=%s error=%s phases=%s backend=%s identity=%+v", tc.name, i, result.status, result.reason, result.stage, result.failure, result.phases, result.backend, result.identity)
				}
				probeCtx, cancelProbe := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancelProbe()
				probe, probeErr := pgx.ConnectConfig(probeCtx, p.DB.Config().ConnConfig.Copy())
				if probeErr != nil {
					t.Fatalf("UNKNOWN: independent observer unavailable: %v", probeErr)
				}
				defer probe.Close(probeCtx)
				fence, fenceErr := probe.Begin(probeCtx)
				if fenceErr != nil {
					t.Fatalf("UNKNOWN: observer transaction unavailable: %v", fenceErr)
				}
				defer fence.Rollback(probeCtx)
				if fenceErr = lockAdmission(probeCtx, fence, pgx.QueryExecModeExec); fenceErr != nil {
					t.Fatalf("UNKNOWN: cannot establish original writer exclusion: %v", fenceErr)
				}
				actual := perfReadReceiptSet(t, probeCtx, fence)
				for i, result := range results {
					if result.status != -2 && result.reason != "persistence_unresolved" {
						continue
					}
					// Presence is event evidence, not attempt commit proof. A
					// reused backend PID is not the original transaction ID.
					known := traced && result.backend != "" && result.backend != "0"
					active := -1
					if known {
						if err := fence.QueryRow(probeCtx, "SELECT count(*)::int FROM pg_stat_activity WHERE datname=current_database() AND pid::text=$1 AND xact_start IS NOT NULL", result.backend).Scan(&active); err != nil {
							t.Fatalf("UNKNOWN: backend activity evidence unavailable: %v", err)
						}
					}
					t.Logf("C2 UNKNOWN readback case=%s request=%d original_status=%d present_at_fence=%t identity_already_expected=%t backend_active_tx=%d backend_known=%t pool_acquired_after_drain=%d", tc.name, i, result.status, actual[result.identity], expected[result.identity], active, known, p.DB.Stat().AcquiredConns())
				}
				t.Fatal("unresolved transport/persistence outcome; do not infer rollback or claim complete identity conservation")
			}
			perfAssertReceiptSet(t, ctx, p, expected)
			var observedNew, observedDuplicate uint64
			for _, topic := range topics {
				a, b := p.Observations.totals(topic)
				observedNew += a
				observedDuplicate += b
			}
			if observedNew != uint64(seeded+newCount) || observedDuplicate != uint64(duplicateCount) {
				t.Fatalf("ACK/commit evidence mismatch new=%d duplicate=%d", observedNew, observedDuplicate)
			}
			assertCount(t, ctx, p, seeded+newCount, "SELECT count(*) FROM app.meli_notification_inbox")
			assertCount(t, ctx, p, beforeGeneration+newCount, "SELECT coalesce(sum(generation),0)::int FROM app.meli_notification_jobs")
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
			slices.Sort(latencies)
			slices.Sort(lags)
			pct := func(a []time.Duration, p int) time.Duration { return a[(len(a)*p+99)/100-1] }
			t.Logf("WH-PERF-01A traffic case=%s n=%d rate=%d concurrency=%d duplicate_target=%d HTTP200=%d HTTP503=%d client_drop=%d new=%d duplicate=%d wall=%s scheduled_over_drain_rps=%.2f confirmed_new_rps=%.2f all_http_p50=%s all_http_p95=%s all_http_p99=%s all_http_max=%s launch_lag_p99=%s pool_acquire_delta=%d pool_wait_delta=%s pool_empty_delta=%d advisory_samples=%d advisory_wait_samples=%d max_advisory_waiters=%d",
				tc.name, n, tc.rate, tc.concurrency, tc.duplicate, ok, rejected, dropped, newCount, duplicateCount, wall,
				float64(n)/wall.Seconds(), float64(newCount)/wall.Seconds(), pct(latencies, 50), pct(latencies, 95), pct(latencies, 99), latencies[len(latencies)-1], pct(lags, 99),
				after.AcquireCount()-before.AcquireCount(), after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount(), waitSamples, waitingSamples, maxWaiters)
		})
	}
}

// Diagnostic replica of the same admission phases, not timing attributed to
// the measured HTTP requests. Capture the full SQL plan inside a rolled-back
// transaction so EXPLAIN ANALYZE cannot leave a synthetic receipt behind.
func TestNotificationPostgresPerformancePhases(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	var samples [5][]time.Duration
	for i := 0; i < 32; i++ {
		start := time.Now()
		conn, err := p.DB.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		samples[0] = append(samples[0], time.Since(start))
		func() {
			defer conn.Release()
			start = time.Now()
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			samples[1] = append(samples[1], time.Since(start))
			start = time.Now()
			if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
				t.Fatal(err)
			}
			samples[2] = append(samples[2], time.Since(start))
			e := Event{ApplicationID: testApp, UserID: testChildA, Topic: testOrder,
				ResourceID: fmt.Sprint(4000000 + i), Key: strings.Repeat("a", 64), ReceivedAt: time.Now()}
			start = time.Now()
			outcome, err := enqueueReceiptOutcome(ctx, tx, e, "webhook", webhookReceiptSQL, pgx.QueryExecModeExec)
			if err != nil || outcome != receiptNew {
				t.Fatalf("phase admission outcome=%s err=%v", outcome, err)
			}
			samples[3] = append(samples[3], time.Since(start))
			start = time.Now()
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			samples[4] = append(samples[4], time.Since(start))
		}()
	}
	for i, name := range []string{"acquire", "begin", "admission_lock", "receipt_sql", "commit"} {
		slices.Sort(samples[i])
		t.Logf("WH-PERF-01A phase name=%s n=32 p50=%s p95=%s max=%s", name, samples[i][15], samples[i][30], samples[i][31])
	}
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
		t.Fatal(err)
	}
	var plan string
	if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, WAL, FORMAT JSON) "+webhookReceiptSQL,
		pgx.QueryExecModeExec, testChildA, testApp, testOrder, "4999999", strings.Repeat("b", 64), time.Now(), "webhook", queueCapacity-1).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	t.Logf("WH-PERF-01A admission_plan=%s", strings.Join(strings.Fields(plan), " "))
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 32, "SELECT count(*) FROM app.meli_notification_inbox")
	assertCount(t, ctx, p, 32, "SELECT count(*) FROM app.meli_notification_jobs")
}

// R500 diagnostic push trigger: preserve original open_r500 case and evidence.
