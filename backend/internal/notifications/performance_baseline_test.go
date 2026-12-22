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
	"testing"
	"time"
)

// This opt-in baseline exercises the current legacy receiver and its real PG17
// admission transaction. It never calls a provider or starts a live worker.
// testDatabase validates loopback, dedicated database name and ownership.
func TestNotificationPostgresPerformanceBaseline(t *testing.T) {
	if os.Getenv("WH_PERF_01A") != "1" {
		t.Skip("explicit isolated WH_PERF_01A=1 required")
	}
	if os.Getenv("TEST_DATABASE_URL") == "" || os.Getenv("TEST_RESTART_PHASE") != "" {
		t.Fatal("performance baseline requires a fresh isolated TEST_DATABASE_URL")
	}

	type scenario struct {
		name     string
		receipts int
		dead     int
		mode     string
		status   int
	}
	cases := []scenario{
		{"empty_distinct", 0, 0, "distinct", 200},
		{"half_distinct", queueCapacity / 2, 0, "distinct", 200},
		{"near_full_distinct", queueCapacity - 96, 0, "distinct", 200},
		{"full_inbox_duplicate", queueCapacity, 0, "duplicate", 200},
		{"full_inbox_new", queueCapacity, 0, "distinct", 503},
		{"full_dead_jobs_new", 0, queueCapacity, "distinct", 503},
		{"hot_resource", 0, 0, "hot", 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			// Explicit tracing for the focused retry only; leave the ordinary
			// CI baseline's workload and assertions unchanged.
			detailed := tc.name == "full_inbox_duplicate" && os.Getenv("WH_PERF_TRACE_DUPLICATE") == "1"
			if detailed {
				p = perfTracedPool(t, ctx, p)
			}
			p.Observations = NewReceiptObservations()
			seedStores(t, ctx, p)
			defer cleanStores(t, ctx, p)
			perfResetQueues(t, ctx, p)

			// Seed only synthetic retained receipts and dead jobs. Fixture
			// insertion is excluded from timing; the measured path is HTTP.
			h := testReceiver(t, p)
			if detailed {
				raw, err := NewReceiver(testApp, token, perfTrackedSink{p})
				if err != nil {
					t.Fatal(err)
				}
				h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					wrapped := &perfReasonWriter{ResponseWriter: w, includeSuccessPhases: true}
					raw.ServeHTTP(wrapped, r.WithContext(context.WithValue(r.Context(), perfReasonKey{}, wrapped)))
				})
			}
			if tc.mode == "duplicate" {
				assertACK(t, h, 200, testOrder, "999", testChildA, "perf-retry")
			}
			mustExec(t, ctx, p, `INSERT INTO app.meli_notification_inbox
				(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id,event_key,source_received_at,source,enqueued_at)
				SELECT $1,$2,'99001',$3,'99011','marketplace_orders',(1000000+n)::text,repeat('a',64),now(),'webhook',now()
				FROM generate_series(1,$4-(SELECT count(*)::int FROM app.meli_notification_inbox)) n`,
				testStoreA, testOwnerA, testApp, tc.receipts)
			mustExec(t, ctx, p, `INSERT INTO app.meli_notification_jobs
				(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id,dead_at)
				SELECT $1,$2,'99001',$3,'99011','marketplace_orders',(2000000+n)::text,now()
				FROM generate_series(1,$4) n`, testStoreA, testOwnerA, testApp, tc.dead)
			mustExec(t, ctx, p, "ANALYZE app.meli_notification_inbox")
			mustExec(t, ctx, p, "ANALYZE app.meli_notification_jobs")

			// The two OFFSET probes are measured independently of admission.
			// Their plans are diagnostic, not a substitute for the HTTP test.
			for _, table := range []string{"meli_notification_inbox", "meli_notification_jobs"} {
				var plan string
				query := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) SELECT 1 FROM app." + table + " OFFSET $1 LIMIT 1"
				if err := p.DB.QueryRow(ctx, query, queueCapacity-1).Scan(&plan); err != nil {
					t.Fatal(err)
				}
				t.Logf("WH-PERF-01A offset table=%s plan=%s", table, strings.Join(strings.Fields(plan), " "))
			}
			var version, syncCommit string
			var receiptBytes, receiptIndexes, jobBytes, jobIndexes int64
			if err := p.DB.QueryRow(ctx, `SELECT current_setting('server_version'),current_setting('synchronous_commit'),
				pg_table_size('app.meli_notification_inbox'),pg_indexes_size('app.meli_notification_inbox'),
				pg_table_size('app.meli_notification_jobs'),pg_indexes_size('app.meli_notification_jobs')`).Scan(
				&version, &syncCommit, &receiptBytes, &receiptIndexes, &jobBytes, &jobIndexes); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(version, "17.") || syncCommit != "on" {
				t.Fatalf("baseline requires PG17 and synchronous_commit=on: version=%s commit=%s", version, syncCommit)
			}
			t.Logf("WH-PERF-01A storage receipts=%d dead=%d receipt_table_bytes=%d receipt_index_bytes=%d job_table_bytes=%d job_index_bytes=%d pool_max=%d pg=%s sync_commit=%s",
				tc.receipts, tc.dead, receiptBytes, receiptIndexes, jobBytes, jobIndexes, p.DB.Config().MaxConns, version, syncCommit)

			expected := perfReceiptSet(t, ctx, p)
			server := httptest.NewServer(h)
			defer server.Close()
			client := server.Client()
			client.Timeout = 2 * time.Second
			const requests, concurrency = 96, 6
			durations := make([]time.Duration, requests)
			statuses := make([]int, requests)
			details := make([]string, requests)
			identities := make([]perfIdentity, requests)
			beforeNew, beforeDuplicate := p.Observations.totals(testOrder)
			var wg sync.WaitGroup
			start := time.Now()
			for worker := 0; worker < concurrency; worker++ {
				wg.Go(func() {
					for i := worker; i < requests; i += concurrency {
						seller := testChildA
						if i%2 == 1 {
							seller = testChildB
						}
						resource := fmt.Sprint(3000000 + i)
						event := fmt.Sprintf("perf-%d", i)
						switch tc.mode {
						case "duplicate":
							seller, resource, event = testChildA, "999", "perf-retry"
						case "hot":
							resource = "999"
						}
						store, owner, parent := testStoreA, testOwnerA, testParentA
						if seller == testChildB {
							store, owner, parent = testStoreB, testOwnerB, testParentB
						}
						identities[i] = perfEventIdentity(store, owner, parent, seller, testOrder, resource, event)
						req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+Path, strings.NewReader(eventBody(testOrder, resource, seller, event)))
						if err != nil {
							t.Error(err)
							return
						}
						req.Header.Set(ingressHeader, token)
						began := time.Now()
						resp, err := client.Do(req)
						durations[i] = time.Since(began)
						if err != nil {
							t.Error(err)
							return
						}
						resp.Body.Close()
						statuses[i] = resp.StatusCode
						if detailed {
							details[i] = fmt.Sprintf("reason=%s stage=%s phases=%s",
								resp.Header.Get("X-Perf-Reason"), resp.Header.Get("X-Perf-Stage"), resp.Header.Get("X-Perf-Phases"))
						}
					}
				})
			}
			wg.Wait()
			wall := time.Since(start)
			var ok, rejected int
			for i, status := range statuses {
				if detailed {
					t.Logf("WH-PERF-01A duplicate_request index=%d status=%d latency=%s %s", i, status, durations[i], details[i])
				}
				if status != tc.status {
					t.Errorf("HTTP status=%d want=%d", status, tc.status)
				}
				switch status {
				case 200:
					ok++
					expected[identities[i]] = true
				case 503:
					rejected++
				}
			}
			afterNew, afterDuplicate := p.Observations.totals(testOrder)
			newCount, duplicateCount := afterNew-beforeNew, afterDuplicate-beforeDuplicate
			wantNew, wantDuplicate, wantJobs := 0, 0, tc.dead
			if tc.status == 200 {
				switch tc.mode {
				case "duplicate":
					wantDuplicate, wantJobs = requests, 1
				case "hot":
					wantNew, wantJobs = requests, 2
				default:
					wantNew, wantJobs = requests, requests
				}
			}
			if newCount != uint64(wantNew) || duplicateCount != uint64(wantDuplicate) || uint64(ok) != newCount+duplicateCount {
				t.Fatalf("counter mismatch new=%d duplicate=%d HTTP200=%d", newCount, duplicateCount, ok)
			}
			perfAssertReceiptSet(t, ctx, p, expected)
			assertCount(t, ctx, p, tc.receipts+wantNew, "SELECT count(*) FROM app.meli_notification_inbox")
			assertCount(t, ctx, p, wantJobs, "SELECT count(*) FROM app.meli_notification_jobs")
			if tc.mode == "duplicate" {
				assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND resource_id='999' AND generation=1", testStoreA)
			}
			if tc.mode == "hot" {
				assertCount(t, ctx, p, 2, "SELECT count(*) FROM app.meli_notification_jobs WHERE generation=48 AND resource_id='999'")
			}
			slices.Sort(durations)
			t.Logf("WH-PERF-01A result case=%s n=%d concurrency=%d HTTP200=%d HTTP503=%d new=%d duplicate=%d offered_rps=%.2f confirmed_new_rps=%.2f wall=%s p50=%s p95=%s p99=%s max=%s",
				tc.name, requests, concurrency, ok, rejected, newCount, duplicateCount, float64(requests)/wall.Seconds(), float64(newCount)/wall.Seconds(), wall,
				durations[(requests*50+99)/100-1], durations[(requests*95+99)/100-1], durations[(requests*99+99)/100-1], durations[requests-1])
			t.Logf("WH-PERF-01A baseline_identity case=%s exact_set=PASS", tc.name)
			// Latencies are recorded, not used as a new optimization SLO.
			// The existing ACKAndCapacity test retains its <500ms gate.
		})
	}
}
