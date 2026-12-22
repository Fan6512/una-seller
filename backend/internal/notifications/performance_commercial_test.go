package notifications

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
)

const perfCommercialStores = 500
const perfCommercialChildren = perfCommercialStores * 5

func perfCommercialStore(store int) string {
	return fmt.Sprintf("98000000-0000-4000-8000-%012d", 1000+store)
}

func perfCommercialOwner(store int) string {
	return fmt.Sprintf("98000000-0000-4000-8000-%012d", 100+store/5)
}

func perfCommercialIdentity(child int, topic, resource, event string) perfIdentity {
	store := child / 5
	return perfEventIdentity(perfCommercialStore(store), perfCommercialOwner(store), fmt.Sprint(91000+store),
		fmt.Sprint(92000+child), topic, resource, event)
}

func perfSeedCommercial(t *testing.T, ctx context.Context, p PostgresInbox) {
	t.Helper()
	if err := migrations.Apply(ctx, p.DB); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		mustExec(t, ctx, p, "INSERT INTO app.users(id) VALUES($1)", perfCommercialOwner(i*5))
	}
	for i := 0; i < perfCommercialStores; i++ {
		mustExec(t, ctx, p, `INSERT INTO app.meli_store_connections
			(id,owner_user_id,seller_id,marketplaces,marketplaces_status,
			 access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at)
			VALUES($1,$2,$3,(SELECT jsonb_agg(jsonb_build_object('user_id',($4::int+n)::text))
			FROM generate_series(0,4) n),'verified',decode('aa','hex'),decode('aa','hex'),now()+interval '1 hour')`,
			perfCommercialStore(i), perfCommercialOwner(i), fmt.Sprint(91000+i), 92000+i*5)
	}
	assertCount(t, ctx, p, 100, "SELECT count(DISTINCT owner_user_id) FROM app.meli_store_connections")
	assertCount(t, ctx, p, 500, "SELECT count(*) FROM app.meli_store_connections")
	assertCount(t, ctx, p, 2500, "SELECT sum(jsonb_array_length(marketplaces))::int FROM app.meli_store_connections")
	mustExec(t, ctx, p, "ANALYZE app.meli_store_connections")
	mustExec(t, ctx, p, `CREATE TABLE public.wh_perf_commercial_projection (
		store_id text,owner_id text,parent_id text,application_id text,topic text,resource_id text,
		finishes int NOT NULL DEFAULT 1,
		PRIMARY KEY(store_id,owner_id,parent_id,application_id,topic,resource_id))`)
}

type perfCommercialRequest struct {
	identity perfIdentity
	event    string
}

type perfCommercialResult struct {
	status  int
	reason  string
	latency time.Duration
	lag     time.Duration
	stage   string
	failure string
	phases  string
}

// A scheduled arrival is distinct from a sent request and a confirmed ACK.
// At rate=0 all requests are released together, rather than fast rejection
// replenishing the offered workload as in a closed-loop benchmark.
func perfCommercialRun(t *testing.T, ctx context.Context, h http.Handler, requests []perfCommercialRequest, rate, maxClients int) ([]perfCommercialResult, time.Duration, time.Duration) {
	t.Helper()
	server := httptest.NewServer(h)
	defer server.Close()
	client := server.Client()
	client.Timeout = 2 * time.Second
	results := make([]perfCommercialResult, len(requests))
	slots := make(chan struct{}, maxClients)
	var wg sync.WaitGroup
	ready := make(chan struct{})
	start := time.Now()
	if rate > 0 {
		close(ready)
	}
	for i, request := range requests {
		scheduled := start
		if rate > 0 {
			scheduled = start.Add(time.Duration(i) * time.Second / time.Duration(rate))
			if wait := time.Until(scheduled); wait > 0 {
				time.Sleep(wait)
			}
		}
		select {
		case slots <- struct{}{}:
		default:
			results[i] = perfCommercialResult{status: -1, reason: "client_drop"}
			continue
		}
		wg.Go(func() {
			defer func() { <-slots }()
			<-ready
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+Path,
				strings.NewReader(eventBody(request.identity.topic, request.identity.resource, request.identity.user, request.event)))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set(ingressHeader, token)
			began := time.Now()
			resp, err := client.Do(req)
			elapsed := time.Since(began)
			if err != nil {
				results[i] = perfCommercialResult{status: -2, reason: "transport_unresolved", latency: elapsed, lag: began.Sub(scheduled)}
				return
			}
			resp.Body.Close()
			results[i] = perfCommercialResult{status: resp.StatusCode, reason: resp.Header.Get("X-Perf-Reason"), latency: elapsed, lag: began.Sub(scheduled),
				stage: resp.Header.Get("X-Perf-Stage"), failure: resp.Header.Get("X-Perf-Error"), phases: resp.Header.Get("X-Perf-Phases")}
		})
	}
	if rate == 0 {
		close(ready)
	}
	launch := time.Since(start)
	wg.Wait()
	return results, launch, time.Since(start)
}

func perfCommercialHandler(t *testing.T, p PostgresInbox) http.Handler {
	t.Helper()
	h, err := NewReceiverForTopics(testApp, token, perfTrackedSink{p}, []string{testOrder, testShipment, "marketplace_claims"})
	if err != nil {
		t.Fatal(err)
	}
	return perfTracked(h)
}

// The expected set starts from measured fixture contents, then adds exactly
// the successful new identities. Read back uncertain outcomes under a fresh
// admission fence, but keep the original uncertainty visible and fail the
// existing zero-unresolved gate even when the durable state is recovered.
type perfReconcileSummary struct {
	uncertain, found, absent, preexisting int
}

func (s perfReconcileSummary) requireConfirmed() error {
	if s.uncertain != 0 {
		return fmt.Errorf("original unresolved transport/persistence gate failed: %d; readback is not an ACK", s.uncertain)
	}
	return nil
}

func perfCommercialCheck(t *testing.T, ctx context.Context, p PostgresInbox, name string, requests []perfCommercialRequest, results []perfCommercialResult, expected map[perfIdentity]bool) {
	t.Helper()
	summary := perfCommercialReconcile(t, ctx, p, name, requests, results, expected)
	if err := summary.requireConfirmed(); err != nil {
		t.Error(err)
	}
}

func perfCommercialReconcile(t *testing.T, ctx context.Context, p PostgresInbox, name string, requests []perfCommercialRequest, results []perfCommercialResult, expected map[perfIdentity]bool) perfReconcileSummary {
	t.Helper()
	if len(requests) != len(results) {
		t.Fatal("incomplete request results")
	}
	type tenant struct {
		offered, ok, rejected, dropped int
		latency                        []time.Duration
	}
	tenants := make(map[string]*tenant)
	reasons := make(map[string]int)
	var accepted, duplicate, rejected, dropped, transport, unresolved int
	uncertain := make(map[int]bool)
	var okLatency, duplicateLatency, rejectLatency, lag []time.Duration
	for i, result := range results {
		k := requests[i].identity
		x := tenants[k.owner]
		if x == nil {
			x = &tenant{}
			tenants[k.owner] = x
		}
		x.offered++
		if (k.topic == "marketplace_items" || k.topic == "user_products") && result.status == http.StatusOK {
			t.Error("disabled or unsupported topic was acknowledged")
		}
		switch result.status {
		case 200:
			if result.reason != "committed" {
				t.Errorf("ACK without confirmed receipt: %s", result.reason)
			}
			x.ok++
			x.latency = append(x.latency, result.latency)
			if expected[k] {
				duplicate++
				duplicateLatency = append(duplicateLatency, result.latency)
			} else {
				accepted++
				okLatency = append(okLatency, result.latency)
			}
			expected[k] = true
		case 400, 403, 503:
			rejected++
			x.rejected++
			reasons[result.reason]++
			rejectLatency = append(rejectLatency, result.latency)
			if result.reason == "persistence_unresolved" || result.reason == "" {
				unresolved++
				uncertain[i] = true
			}
		case -1:
			dropped++
			x.dropped++
		case -2:
			transport++
			unresolved++
			uncertain[i] = true
		default:
			t.Errorf("unexpected HTTP status %d", result.status)
			unresolved++
			uncertain[i] = true
		}
		if result.status > 0 {
			lag = append(lag, result.lag)
		}
	}
	t.Logf("WH-PERF-01A commercial_accounting case=%s scheduled=%d sent=%d new=%d duplicate=%d rejected=%d client_drop=%d transport_unresolved=%d unresolved=%d reasons=%v",
		name, len(requests), len(requests)-dropped, accepted, duplicate, rejected, dropped, transport, unresolved, reasons)
	t.Logf("WH-PERF-01A commercial_latency case=%s new=(%s) duplicate=(%s) rejected=(%s) launch_lag=(%s)",
		name, perfLatency(okLatency), perfLatency(duplicateLatency), perfLatency(rejectLatency), perfLatency(lag))
	if accepted+duplicate+rejected+dropped+transport != len(requests) || (accepted+duplicate == 0 && unresolved == 0) {
		t.Error("invalid load accounting")
	}
	// A fresh fence is essential after a client-side COMMIT timeout.
	// Never treat HTTP503 as a confirmed rollback. Keep exact acknowledged
	// and unacknowledged durable sets distinct; no retries in this window.
	actual := perfFencedReceiptSet(t, p)
	var found, absent, preexisting int
	for i := range uncertain {
		k := requests[i].identity
		result := results[i]
		state := "absent_at_fence"
		switch {
		case expected[k]:
			preexisting++
			state = "already_expected"
		case actual[k]:
			found++
			expected[k] = true
			state = "present_without_ack"
		default:
			absent++
		}
		t.Logf("WH-PERF-01A uncertain_receipt case=%s request_index=%d synthetic_owner=%s event_key=%s status=%d stage=%s error_class=%s phases=%s readback=%s",
			name, i, k.owner, k.key, result.status, result.stage, result.failure, result.phases, state)
	}
	t.Logf("WH-PERF-01A commercial_reconcile case=%s uncertain=%d present_without_ack=%d absent_at_fence=%d already_expected=%d",
		name, unresolved, found, absent, preexisting)
	perfAssertReceiptSet(t, ctx, p, expected)
	var zeroSuccess int
	for owner, x := range tenants {
		if x.ok == 0 {
			zeroSuccess++
		}
		t.Logf("WH-PERF-01A tenant case=%s synthetic_owner=%s offered=%d ack=%d rejected=%d client_drop=%d ack_latency=(%s)",
			name, owner, x.offered, x.ok, x.rejected, x.dropped, perfLatency(x.latency))
	}
	t.Logf("WH-PERF-01A tenant_summary case=%s owners=%d zero_success=%d", name, len(tenants), zeroSuccess)
	return perfReconcileSummary{uncertain: unresolved, found: found, absent: absent, preexisting: preexisting}
}

// Capture only bounded receiver outcome codes from the actual logger in
// this isolated, sequential test process. Forward the original log intact.
// The receiver deliberately does not expose request identities in logs;
// classification below reconciles aggregates, not individual slot rejects.
type perfReceiverLog struct {
	mu     sync.Mutex
	output io.Writer
	counts map[string]int
}

func (l *perfReceiverLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range strings.Split(string(b), "\n") {
		if _, tail, ok := strings.Cut(line, "notification receiver outcome="); ok {
			code, _, _ := strings.Cut(tail, " ")
			switch code {
			case "slot_exhausted", "topic_disabled", "unsupported_topic":
				l.counts[code]++
			default:
				l.counts["other"]++
			}
		}
	}
	return l.output.Write(b)
}

func TestNotificationPostgresPerformanceCommercial(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	perfSeedCommercial(t, ctx, p)
	var version, fsync, fullPage, synchronous string
	if err := p.DB.QueryRow(ctx, `SELECT current_setting('server_version'),current_setting('fsync'),
		current_setting('full_page_writes'),current_setting('synchronous_commit')`).Scan(&version, &fsync, &fullPage, &synchronous); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(version, "17.") || fsync != "on" || fullPage != "on" || synchronous != "on" {
		t.Fatalf("durability configuration %s %s %s %s", version, fsync, fullPage, synchronous)
	}
	t.Logf("WH-PERF-01A commercial_config owners=100 stores=500 mappings=2500 pg=%s fsync=%s full_page_writes=%s synchronous_commit=%s pool_max=%d",
		version, fsync, fullPage, synchronous, p.DB.Config().MaxConns)

	// TestDatabase creates a fresh one-minute context per subtest. The
	// database is shared within this process, but physical queue relations
	// are reset before each controlled experiment.
	for _, tc := range []struct {
		name   string
		seed   int
		hot    bool
		worker bool
	}{
		{"uniform_100", 0, false, false},
		{"near_full_100", 18000, false, false},
		{"hot80_worker", 10000, true, true},
		{"hot80_no_worker", 10000, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			perfResetQueues(t, ctx, p)
			mustExec(t, ctx, p, "TRUNCATE public.wh_perf_commercial_projection")
			p.Observations = NewReceiptObservations()
			p = perfTracedPool(t, ctx, p)
			mustExec(t, ctx, p, `INSERT INTO app.meli_notification_inbox
				(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id,event_key,source_received_at,source)
				SELECT $1,$2,'91000',$3,'92000','marketplace_orders',(1000000+n)::text,repeat('a',64),now(),'webhook'
				FROM generate_series(1,$4) n`, perfCommercialStore(0), perfCommercialOwner(0), testApp, tc.seed)
			mustExec(t, ctx, p, "ANALYZE app.meli_notification_inbox")
			expected := perfReceiptSet(t, ctx, p)
			if len(expected) != tc.seed {
				t.Fatal("invalid fixture receipt count")
			}
			// Full CTE plan at each initial occupancy, with a real transaction
			// and rollback; not the timing of concurrent HTTP traffic.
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
				pgx.QueryExecModeExec, "94499", testApp, testOrder, "8999999", strings.Repeat("c", 64), time.Now(), "webhook", queueCapacity-1).Scan(&plan); err != nil {
				t.Fatal(err)
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			perfAssertReceiptSet(t, ctx, p, expected)
			t.Logf("WH-PERF-01A commercial_plan case=%s initial_receipts=%d plan=%s", tc.name, tc.seed, strings.Join(strings.Fields(plan), " "))

			// The production Run ticker uses only synthetic preparation.
			// Projection keys and completion counts are committed in PG.
			workerCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			if tc.worker {
				prepare := func(_ context.Context, j Job) (VerifiedResource, error) {
					return VerifiedResource{Topic: j.Topic, ResourceID: j.ResourceID, SellerID: j.NotificationUserID,
						Apply: func(ctx context.Context, w LocalWriter) error {
							_, err := w.Exec(ctx, `INSERT INTO public.wh_perf_commercial_projection
								(store_id,owner_id,parent_id,application_id,topic,resource_id)
								VALUES($1,$2,$3,$4,$5,$6)
								ON CONFLICT(store_id,owner_id,parent_id,application_id,topic,resource_id)
								DO UPDATE SET finishes=wh_perf_commercial_projection.finishes+1`,
								j.StoreID, j.OwnerID, j.ParentSellerID, j.ApplicationID, j.Topic, j.ResourceID)
							return err
						}}, nil
				}
				w := NewWorker(p, testApp, map[string]Prepare{testOrder: prepare, testShipment: prepare, "marketplace_claims": prepare})
				go func() {
					defer close(done)
					w.Run(workerCtx, log.New(io.Discard, "", 0))
				}()
			} else {
				close(done)
			}
			defer func() {
				cancel()
				<-done
			}()

			const rate, seconds = 100, 30
			topics := []string{testOrder, testShipment, "marketplace_claims"}
			requests := make([]perfCommercialRequest, rate*seconds)
			for i := range requests {
				child := i % perfCommercialChildren
				topic := topics[i%len(topics)]
				resource := fmt.Sprint(3000000 + i)
				if tc.hot {
					if i%5 != 4 {
						child, topic, resource = 0, testOrder, "3999999"
					} else {
						// Cover all remaining 99 owners, not just early stores.
						child = 25 + ((i/5)%99)*25 + ((i / 495) % 25)
					}
				}
				// Mix disabled and unsupported product-like events into the
				// hot owner's traffic without granting them admission.
				if tc.hot && i%20 == 0 {
					topic, resource = "marketplace_items", fmt.Sprintf("MLM%d", 3000000+i)
				} else if tc.hot && i%20 == 5 {
					topic, resource = "user_products", fmt.Sprint(3000000+i)
				}
				event := fmt.Sprintf("commercial-%d", i)
				requests[i] = perfCommercialRequest{perfCommercialIdentity(child, topic, resource, event), event}
			}
			// A low-frequency observer uses a separate connection; the
			// earlier 7-store no-monitor case provides a limited overhead
			// comparison, not a correction factor for this workload.
			monitor, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer monitor.Close(ctx)
			monitorCtx, stopMonitor := context.WithCancel(ctx)
			defer stopMonitor()
			monitorDone := make(chan struct{})
			var samples, blocked, maxWaiters, rowBlocked, ioWait, walWait int
			go func() {
				defer close(monitorDone)
				ticker := time.NewTicker(10 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-monitorCtx.Done():
						return
					case <-ticker.C:
						var waiting, rows, io, wal int
						err := monitor.QueryRow(monitorCtx, `SELECT
							count(*) FILTER (WHERE wait_event_type='Lock' AND wait_event='advisory')::int,
							count(*) FILTER (WHERE wait_event_type='Lock' AND wait_event IN ('tuple','transactionid'))::int,
							count(*) FILTER (WHERE wait_event_type='IO')::int,
							count(*) FILTER (WHERE wait_event LIKE 'WAL%')::int
							FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid()`).Scan(&waiting, &rows, &io, &wal)
						if err != nil {
							if monitorCtx.Err() == nil {
								t.Errorf("commercial lock sampler: %v", err)
							}
							return
						}
						samples++
						if waiting > 0 {
							blocked++
						}
						maxWaiters = max(maxWaiters, waiting)
						if rows > 0 {
							rowBlocked++
						}
						if io > 0 {
							ioWait++
						}
						if wal > 0 {
							walWait++
						}
					}
				}
			}()
			before := p.DB.Stat()
			originalLog := log.Writer()
			receiverLog := &perfReceiverLog{output: originalLog, counts: make(map[string]int)}
			log.SetOutput(receiverLog)
			defer log.SetOutput(originalLog)
			results, launch, drain := perfCommercialRun(t, ctx, perfCommercialHandler(t, p), requests, rate, 32)
			log.SetOutput(originalLog)
			receiverLog.mu.Lock()
			slots := receiverLog.counts["slot_exhausted"]
			disabledLogs := receiverLog.counts["topic_disabled"]
			unsupportedLogs := receiverLog.counts["unsupported_topic"]
			otherLogs := receiverLog.counts["other"]
			receiverLog.mu.Unlock()
			stopMonitor()
			<-monitorDone
			cancel()
			<-done
			after := p.DB.Stat()
			if samples == 0 {
				t.Fatal("commercial lock monitor did not run")
			}
			t.Logf("WH-PERF-01A commercial_lock case=%s samples=%d blocked_samples=%d max_advisory_waiters=%d row_lock_samples=%d io_samples=%d wal_samples=%d", tc.name, samples, blocked, maxWaiters, rowBlocked, ioWait, walWait)
			perfCommercialCheck(t, ctx, p, tc.name, requests, results, expected)
			// The receiver takes a slot before parsing a topic. Thus an
			// offered disabled/unsupported topic can receive a slot 503
			// instead of its usual topic rejection. Reconcile HTTP outcomes
			// against actual receiver logs; do not infer an unlogged cause.
			var disabled503, unsupported400, unsupported503, capacity, core503, budget503, unknown int
			for i, result := range results {
				topic := requests[i].identity.topic
				switch {
				case topic == "marketplace_items" && result.status == 503 && result.reason == "pre_enqueue_503":
					disabled503++
				case topic == "user_products" && result.status == 400 && result.reason == "pre_enqueue_400":
					unsupported400++
				case topic == "user_products" && result.status == 503 && result.reason == "pre_enqueue_503":
					unsupported503++
				case topic == "marketplace_items" || topic == "user_products":
					unknown++
				case result.status == 200 && result.reason == "committed":
				case result.status == 503 && result.reason == "capacity":
					capacity++
				case result.status == 503 && result.reason == "pre_enqueue_503":
					core503++
				case result.status == 503 && result.reason == "precommit_budget":
					budget503++
				default:
					unknown++
				}
			}
			wantTopic := 0
			if tc.hot {
				wantTopic = 150
			}
			// Capacity refusals require an actual full receipt fixture;
			// the final near-full fixture must still reach the hard limit.
			// Slot rejections are a measured baseline deficiency, not a
			// correctness failure or an acceptable future commercial SLO.
			capacityOK := capacity == 0 && tc.seed != 18000 ||
				tc.seed == 18000 && len(expected) == queueCapacity && capacity > 0
			classified := unknown == 0 && otherLogs == 0 && disabled503 == wantTopic &&
				unsupported400+unsupported503 == wantTopic && disabledLogs <= disabled503 &&
				unsupportedLogs == unsupported400 &&
				slots == core503+unsupported503+disabled503-disabledLogs && capacityOK
			t.Logf("WH-PERF-01A commercial_rejections case=%s disabled=%d unsupported=%d capacity=%d slot_exhausted=%d core_pre_enqueue_503=%d precommit_budget_503=%d topic_slot_503=%d unexpected_http=%d unexpected_receiver_logs=%d classified=%t zero_slot_target_met=%t",
				tc.name, disabledLogs, unsupportedLogs, capacity, slots, core503, budget503, unsupported503+disabled503-disabledLogs, unknown, otherLogs, classified, slots == 0)
			if !classified {
				t.Error("commercial HTTP rejection distribution does not reconcile with receiver evidence and capacity contract")
			}
			if len(expected) > queueCapacity {
				t.Fatal("receipt capacity exceeded")
			}
			// The union of pending/leased jobs and committed mock projections
			// must match admitted resources, excluding historical seed receipts.
			assertCount(t, ctx, p, 0, `WITH wanted AS (
				SELECT DISTINCT store_id::text AS store_id,owner_user_id::text AS owner_id,parent_seller_id AS parent_id,application_id,topic,resource_id
				FROM app.meli_notification_inbox WHERE resource_id::bigint>=3000000
			), covered AS (
				SELECT store_id::text,owner_user_id::text,parent_seller_id,application_id,topic,resource_id FROM app.meli_notification_jobs WHERE dead_at IS NULL
				UNION SELECT store_id,owner_id,parent_id,application_id,topic,resource_id FROM public.wh_perf_commercial_projection
			), missing AS (SELECT * FROM wanted EXCEPT SELECT * FROM covered),
			extra AS (SELECT * FROM covered EXCEPT SELECT * FROM wanted)
			SELECT (SELECT count(*) FROM missing)+(SELECT count(*) FROM extra)`)
			assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.meli_notification_jobs WHERE dead_at IS NOT NULL")
			if !tc.worker {
				assertCount(t, ctx, p, 0, `WITH r AS (
					SELECT store_id,owner_user_id,parent_seller_id,application_id,topic,resource_id,count(*) AS generations
					FROM app.meli_notification_inbox WHERE resource_id::bigint>=3000000 GROUP BY 1,2,3,4,5,6
				) SELECT count(*) FROM r FULL JOIN app.meli_notification_jobs j
				USING(store_id,owner_user_id,parent_seller_id,application_id,topic,resource_id)
				WHERE r.generations IS DISTINCT FROM j.generation`)
			}
			var jobs, projected, finishes int
			if err := p.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM app.meli_notification_jobs),
				count(*),coalesce(sum(finishes),0)::int FROM public.wh_perf_commercial_projection`).Scan(&jobs, &projected, &finishes); err != nil {
				t.Fatal(err)
			}
			if !tc.worker && (projected != 0 || finishes != 0) {
				t.Fatal("unexpected mock projection without worker")
			}
			if tc.worker && finishes == 0 {
				t.Fatal("worker coexistence did not commit any synthetic projections")
			}
			t.Logf("WH-PERF-01A commercial_result case=%s target_rate=%d scheduled_seconds=%d launch_wall=%s drain_wall=%s receipts=%d jobs=%d projected_resources=%d committed_finishes=%d pool_wait_delta=%s pool_empty_delta=%d external_requests=0",
				tc.name, rate, seconds, launch, drain, len(expected), jobs, projected, finishes,
				after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount())
		})
	}
}
