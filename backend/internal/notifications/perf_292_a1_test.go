package notifications

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// #292-A1 is a diagnostic only. The original PERF-A suite remains unchanged.
const (
	a1Rate      = 100
	a1Seconds   = 30
	a1Clients   = 32
	a1N         = a1Rate * a1Seconds
	a1SampleCap = 3500
	a1DetailCap = 256
)

type a1RequestTrace struct {
	handlerStart, bodyStart, handlerEnd time.Duration
	sinkStart, sinkEnd                  time.Duration
	pid                                 uint32
	phases                              perfQueryTrace
}

type a1TraceKey struct{}

type a1Tracer struct{ perfAdmissionTracer }

func (a1Tracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if r, ok := ctx.Value(a1TraceKey{}).(*a1RequestTrace); ok {
		r.pid = conn.PgConn().PID()
	}
	return (perfAdmissionTracer{}).TraceQueryStart(ctx, conn, data)
}

type a1Sink struct {
	p      PostgresInbox
	origin time.Time
}

func (s a1Sink) Enqueue(ctx context.Context, e Event) error {
	r, ok := ctx.Value(a1TraceKey{}).(*a1RequestTrace)
	if !ok {
		return fmt.Errorf("missing isolated diagnostic request identity")
	}
	r.sinkStart = time.Since(s.origin)
	defer func() { r.sinkEnd = time.Since(s.origin) }()
	return perfTrackEnqueue(ctx, e, func(ctx context.Context, e Event) error {
		trace, _ := ctx.Value(perfQueryTraceKey{}).(*perfQueryTrace)
		err := s.p.Enqueue(ctx, e)
		if trace != nil {
			if trace.stage == "acquire" {
				trace.acquire = time.Since(trace.started)
			}
			r.phases = *trace
		}
		return err
	})
}

type a1Body struct {
	io.ReadCloser
	first func()
}

func (b a1Body) Read(p []byte) (int, error) {
	b.first()
	return b.ReadCloser.Read(p)
}

// The receiver's private slot channel is not instrumented. First body read
// is AFTER slot acquisition; handler return is AFTER release. The interval
// is a proxy, not an exact slot occupancy measurement.
func a1Handler(h http.Handler, origin time.Time, traces []a1RequestTrace) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		i, err := strconv.Atoi(req.Header.Get("X-A1-Index"))
		if err != nil || i < 0 || i >= len(traces) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r := &traces[i]
		r.handlerStart = time.Since(origin)
		defer func() { r.handlerEnd = time.Since(origin) }()
		req.Body = a1Body{req.Body, func() {
			if r.bodyStart == 0 {
				r.bodyStart = time.Since(origin)
			}
		}}
		h.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), a1TraceKey{}, r)))
	})
}

type a1ClientTrace struct {
	scheduled, start, end time.Duration
}

// Same arrival schedule, nonblocking client slots, HTTP client timeout and
// payload generation as perfCommercialRun. Both arms use this harness.
// Only the enhanced arm inspects the synthetic request index on the server.
func a1Run(t *testing.T, ctx context.Context, h http.Handler, origin time.Time, requests []perfCommercialRequest) ([]perfCommercialResult, []a1ClientTrace, time.Duration, time.Duration) {
	t.Helper()
	server := httptest.NewServer(h)
	defer server.Close()
	client := server.Client()
	client.Timeout = 2 * time.Second
	results := make([]perfCommercialResult, len(requests))
	times := make([]a1ClientTrace, len(requests))
	slots := make(chan struct{}, a1Clients)
	var wg sync.WaitGroup
	start := time.Now()
	for i, request := range requests {
		scheduled := start.Add(time.Duration(i) * time.Second / a1Rate)
		times[i].scheduled = scheduled.Sub(origin)
		if wait := time.Until(scheduled); wait > 0 {
			time.Sleep(wait)
		}
		select {
		case slots <- struct{}{}:
		default:
			results[i] = perfCommercialResult{status: -1, reason: "client_drop"}
			continue
		}
		wg.Go(func() {
			defer func() { <-slots }()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+Path,
				strings.NewReader(eventBody(request.identity.topic, request.identity.resource, request.identity.user, request.event)))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set(ingressHeader, token)
			req.Header.Set("X-A1-Index", strconv.Itoa(i))
			began := time.Now()
			times[i].start = began.Sub(origin)
			resp, err := client.Do(req)
			elapsed := time.Since(began)
			times[i].end = began.Add(elapsed).Sub(origin)
			if err != nil {
				results[i] = perfCommercialResult{status: -2, reason: "transport_unresolved", latency: elapsed, lag: began.Sub(scheduled)}
				return
			}
			resp.Body.Close()
			results[i] = perfCommercialResult{status: resp.StatusCode, reason: resp.Header.Get("X-Perf-Reason"), latency: elapsed, lag: began.Sub(scheduled),
				stage: resp.Header.Get("X-Perf-Stage"), failure: resp.Header.Get("X-Perf-Error"), phases: resp.Header.Get("X-Perf-Phases")}
		})
	}
	launch := time.Since(start)
	wg.Wait()
	return results, times, launch, time.Since(start)
}

const a1MonitorSQL = `SELECT
	count(*) FILTER (WHERE wait_event_type='Lock' AND wait_event='advisory')::int,
	count(*) FILTER (WHERE wait_event_type='Lock' AND wait_event IN ('tuple','transactionid'))::int,
	count(*) FILTER (WHERE wait_event_type='IO')::int,
	count(*) FILTER (WHERE wait_event LIKE 'WAL%')::int
	FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid()`

// Bound retained samples and omit query text, arguments, usernames and payloads.
const a1EnhancedSQL = `SELECT
	count(*) FILTER (WHERE wait_event_type='Lock' AND wait_event='advisory')::int,
	count(*) FILTER (WHERE wait_event_type='Lock' AND wait_event IN ('tuple','transactionid'))::int,
	count(*) FILTER (WHERE wait_event_type='IO')::int,
	count(*) FILTER (WHERE wait_event LIKE 'WAL%')::int,
	COALESCE(jsonb_agg(jsonb_build_object('pid',pid,'state',state,'wait_type',wait_event_type,
	'wait',wait_event,'blockers',pg_blocking_pids(pid),'xact_age_us',
	(EXTRACT(EPOCH FROM (clock_timestamp()-xact_start))*1000000)::bigint))
	FILTER (WHERE state IS DISTINCT FROM 'idle'),'[]'::jsonb)::text
	FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid()`

type a1DBSample struct {
	at, elapsed            time.Duration
	advisory, row, io, wal int
	acquired, idle, total  int32
	detail                 string
}

type a1MonitorResult struct {
	samples  []a1DBSample
	overflow int
	err      error
}

func a1Monitor(ctx context.Context, conn *pgx.Conn, pool *pgxpool.Pool, origin time.Time, enhanced bool, ready chan<- struct{}, out chan<- a1MonitorResult) {
	m := a1MonitorResult{samples: make([]a1DBSample, 0, a1SampleCap)}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	close(ready)
	defer func() { out <- m }()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			begin := time.Now()
			s := a1DBSample{at: begin.Sub(origin)}
			if enhanced {
				m.err = conn.QueryRow(ctx, a1EnhancedSQL).Scan(&s.advisory, &s.row, &s.io, &s.wal, &s.detail)
			} else {
				m.err = conn.QueryRow(ctx, a1MonitorSQL).Scan(&s.advisory, &s.row, &s.io, &s.wal)
			}
			if m.err != nil {
				if ctx.Err() != nil {
					m.err = nil
				}
				return
			}
			s.elapsed = time.Since(begin)
			if enhanced {
				stat := pool.Stat()
				s.acquired, s.idle, s.total = stat.AcquiredConns(), stat.IdleConns(), stat.TotalConns()
			}
			if len(m.samples) < a1SampleCap {
				m.samples = append(m.samples, s)
			} else {
				m.overflow++
			}
		}
	}
}

func a1Resources(t *testing.T, ctx context.Context, conn *pgx.Conn, label string) {
	t.Helper()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	t.Logf("A1 resource %s gomaxprocs=%d goroutines=%d gc=%d pause_ns=%d heap=%d", label, runtime.GOMAXPROCS(0), runtime.NumGoroutine(), mem.NumGC, mem.PauseTotalNs, mem.HeapAlloc)
	for _, path := range []string{"/proc/stat", "/proc/pressure/cpu", "/proc/pressure/io", "/sys/fs/cgroup/cpu.stat", "/sys/fs/cgroup/io.stat"} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Logf("A1 host %s path=%s unavailable", label, path)
			continue
		}
		if path == "/proc/stat" {
			b = []byte(strings.SplitN(string(b), "\n", 2)[0])
		}
		if len(b) > 4096 {
			t.Logf("A1 host %s path=%s truncated=true", label, path)
			b = b[:4096]
		}
		t.Logf("A1 host %s path=%s values=%q", label, path, string(b))
	}
	for _, view := range []string{"pg_stat_io", "pg_stat_wal", "pg_stat_checkpointer", "pg_stat_database"} {
		var data string
		query := "SELECT COALESCE(jsonb_agg(to_jsonb(s)), '[]'::jsonb)::text FROM " + view + " s"
		if view == "pg_stat_database" {
			query += " WHERE datname=current_database()"
		}
		if err := conn.QueryRow(ctx, query).Scan(&data); err != nil {
			t.Logf("A1 pg %s view=%s unavailable", label, view)
		} else if len(data) > 32768 {
			t.Logf("A1 pg %s view=%s unavailable=oversize", label, view)
		} else {
			t.Logf("A1 pg %s view=%s values=%s", label, view, data)
		}
	}
}

func a1Report(t *testing.T, enhanced bool, results []perfCommercialResult, clients []a1ClientTrace, traces []a1RequestTrace, m a1MonitorResult) {
	t.Helper()
	var ack, slot, unknown, dropped, other, slow, emitted, missingTrace int
	var okLatency, lag, monitorLatency []time.Duration
	phaseNames := []string{"acquire", "begin", "admission", "receipt_sql", "commit", "sink", "body_to_handler_return"}
	phaseSamples := make([][]time.Duration, len(phaseNames))
	for i, r := range results {
		switch {
		case r.status == 200 && r.reason == "committed":
			ack++
			okLatency = append(okLatency, r.latency)
		case r.status == 503 && r.reason == "pre_enqueue_503":
			slot++
		case r.status == -1:
			dropped++
		case r.status == -2 || r.reason == "persistence_unresolved" || r.reason == "":
			unknown++
		default:
			other++
		}
		if r.status > 0 {
			lag = append(lag, r.lag)
		}
		tr := &traces[i]
		if enhanced {
			if r.status == 200 && (tr.sinkEnd == 0 || tr.phases.commit == 0 || tr.pid == 0) {
				missingTrace++
			}
			values := []time.Duration{tr.phases.acquire, tr.phases.begin, tr.phases.admission, tr.phases.receipt, tr.phases.commit, tr.sinkEnd - tr.sinkStart, tr.handlerEnd - tr.bodyStart}
			for j, value := range values {
				if value > 0 && (j != 6 || tr.bodyStart != 0) {
					phaseSamples[j] = append(phaseSamples[j], value)
				}
			}
		}
		if r.status != 200 || r.latency >= 20*time.Millisecond {
			slow++
			if emitted < a1DetailCap {
				emitted++
				t.Logf("A1 request i=%d status=%d reason=%s schedule=%s client_start=%s client_end=%s handler_start=%s body_start=%s sink_start=%s sink_end=%s handler_end=%s pid=%d stage=%s phases=%s failure_phases=%s",
					i, r.status, r.reason, clients[i].scheduled, clients[i].start, clients[i].end, tr.handlerStart, tr.bodyStart, tr.sinkStart, tr.sinkEnd, tr.handlerEnd, tr.pid, tr.phases.stage, tr.phases.format(), r.phases)
			}
		}
	}
	var blocked, ioWait, rowWait, walWait, maxWait, full, dbDetails int
	for _, s := range m.samples {
		monitorLatency = append(monitorLatency, s.elapsed)
		if s.advisory > 0 {
			blocked++
			maxWait = max(maxWait, s.advisory)
		}
		if s.io > 0 {
			ioWait++
		}
		if s.row > 0 {
			rowWait++
		}
		if s.wal > 0 {
			walWait++
		}
		if enhanced && s.acquired == 4 {
			full++
		}
		// Retain every sampled time window, including quiet intervals. B has
		// bounded 3500 samples and four test-pool connections.
		if enhanced {
			dbDetails++
			t.Logf("A1 db at=%s query=%s advisory=%d row=%d io=%d wal=%d acquired=%d idle=%d total=%d backends=%s",
				s.at, s.elapsed, s.advisory, s.row, s.io, s.wal, s.acquired, s.idle, s.total, s.detail)
		}
	}
	for j, name := range phaseNames {
		t.Logf("A1 phase name=%s enhanced=%t %s", name, enhanced, perfLatency(phaseSamples[j]))
	}
	t.Logf("A1 monitor samples=%d overflow=%d advisory_samples=%d max_advisory=%d row_samples=%d io_samples=%d wal_samples=%d pool_full_samples=%d detailed=%d query_latency=(%s)",
		len(m.samples), m.overflow, blocked, maxWait, rowWait, ioWait, walWait, full, dbDetails, perfLatency(monitorLatency))
	t.Logf("A1 accounting enhanced=%t scheduled=%d ack=%d slot=%d unknown=%d client_drop=%d other=%d slow_or_failed=%d detail=%d detail_overflow=%d missing_ack_trace=%d ack_latency=(%s) lag=(%s)",
		enhanced, len(results), ack, slot, unknown, dropped, other, slow, emitted, slow-emitted, missingTrace, perfLatency(okLatency), perfLatency(lag))
	if ack+slot+unknown+dropped+other != a1N || unknown != 0 || dropped != 0 || other != 0 || missingTrace != 0 {
		t.Error("A1 safety/accounting/trace evidence failed; retain results")
	}
	if m.err != nil || len(m.samples) < 2500 || m.overflow != 0 {
		t.Errorf("A1 incomplete monitor evidence: error=%t samples=%d overflow=%d", m.err != nil, len(m.samples), m.overflow)
	}
	// Overflow is not a reason to discard a round. It explicitly limits
	// attribution; the underlying safety and receipt assertions still run.
}

func TestNotificationPostgresPerf292A1(t *testing.T) {
	mode := os.Getenv("WH_PERF_292_A1")
	if mode == "" {
		t.Skip("explicit #292-A1 diagnostic required")
	}
	if mode != "A" && mode != "B" {
		t.Fatal("invalid A1 arm")
	}
	perfRequireIsolation(t)
	enhanced := mode == "B"
	ctx, p := testDatabase(t)
	perfSeedCommercial(t, ctx, p)
	perfResetQueues(t, ctx, p)
	mustExec(t, ctx, p, "ANALYZE app.meli_notification_inbox")
	p.Observations = NewReceiptObservations()
	cfg := p.DB.Config()
	// Set the pool limit on the pool config, not the DSN: the isolated
	// database administrator parses the DSN as a plain pgx connection.
	cfg.MaxConns = 4
	cfg.ConnConfig.Tracer = perfAdmissionTracer{}
	if enhanced {
		cfg.ConnConfig.Tracer = a1Tracer{}
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	p.DB.Close()
	p.DB = db
	var version, fsync, fullPage, synchronous string
	if err := db.QueryRow(ctx, "SELECT current_setting('server_version'),current_setting('fsync'),current_setting('full_page_writes'),current_setting('synchronous_commit')").Scan(&version, &fsync, &fullPage, &synchronous); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(version, "17.") || fsync != "on" || fullPage != "on" || synchronous != "on" || db.Config().MaxConns != 4 || ackBudget != 400*time.Millisecond || queueCapacity != 20000 {
		t.Fatal("A1 frozen durability/capacity configuration mismatch")
	}
	t.Logf("A1 config mode=%s pg=%s fsync=%s full_page_writes=%s synchronous_commit=%s pool=%d rate=%d seconds=%d clients=%d budget=%s capacity=%d owners=100 stores=500 mappings=2500 worker=false", mode, version, fsync, fullPage, synchronous, db.Config().MaxConns, a1Rate, a1Seconds, a1Clients, ackBudget, queueCapacity)
	expected := perfReceiptSet(t, ctx, p)
	if len(expected) != 0 {
		t.Fatal("A1 fixture not empty")
	}
	// Match the original commercial test's rollback-only plan warmup.
	tx, err := db.Begin(ctx)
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
	topics := []string{testOrder, testShipment, "marketplace_claims"}
	requests := make([]perfCommercialRequest, a1N)
	for i := range requests {
		event := fmt.Sprintf("commercial-%d", i)
		requests[i] = perfCommercialRequest{perfCommercialIdentity(i%perfCommercialChildren, topics[i%len(topics)], fmt.Sprint(3000000+i), event), event}
	}
	observer, err := pgx.ConnectConfig(ctx, db.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close(context.Background())
	a1Resources(t, ctx, observer, "before")
	origin := time.Now()
	traces := make([]a1RequestTrace, a1N)
	var h http.Handler
	if enhanced {
		receiver, err := NewReceiverForTopics(testApp, token, a1Sink{p, origin}, topics)
		if err != nil {
			t.Fatal(err)
		}
		h = a1Handler(perfTracked(receiver), origin, traces)
	} else {
		h = perfCommercialHandler(t, p)
	}
	monitorCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready, out := make(chan struct{}), make(chan a1MonitorResult, 1)
	go a1Monitor(monitorCtx, observer, db, origin, enhanced, ready, out)
	<-ready
	before := db.Stat()
	originalLog := log.Writer()
	receiverLog := &perfReceiverLog{output: originalLog, counts: make(map[string]int)}
	log.SetOutput(receiverLog)
	defer log.SetOutput(originalLog)
	results, clients, launch, drain := a1Run(t, ctx, h, origin, requests)
	log.SetOutput(originalLog)
	cancel()
	m := <-out
	after := db.Stat()
	// The cancellation of an active query may close the observer connection.
	// Use a fresh independent observer for post-load stats.
	post, err := pgx.ConnectConfig(ctx, db.Config().ConnConfig.Copy())
	if err != nil {
		t.Log("A1 post resource evidence unavailable")
		t.Error("A1 post observer connection failed")
	} else {
		a1Resources(t, ctx, post, "after")
		post.Close(context.Background())
	}
	t.Logf("A1 pool launch=%s drain=%s acquire_delta=%s empty_delta=%d", launch, drain, after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount())
	a1Report(t, enhanced, results, clients, traces, m)
	var explicitSlots int
	for _, r := range results {
		if r.status == 503 && r.reason == "pre_enqueue_503" {
			explicitSlots++
		}
	}
	receiverLog.mu.Lock()
	classified := receiverLog.counts["slot_exhausted"] == explicitSlots && receiverLog.counts["other"] == 0 && receiverLog.counts["topic_disabled"] == 0 && receiverLog.counts["unsupported_topic"] == 0
	receiverLog.mu.Unlock()
	t.Logf("A1 rejections explicit_slots=%d classified=%t zero_slot_target_met=%t", explicitSlots, classified, explicitSlots == 0)
	if !classified {
		t.Error("A1 receiver classification mismatch")
	}
	perfCommercialCheck(t, ctx, p, "292_a1_"+mode, requests, results, expected)
	assertCount(t, ctx, p, len(expected), "SELECT count(*) FROM app.meli_notification_jobs")
	t.Log("A1 receipt_and_job_reconciliation completed; diagnostic only")
}
