package notifications

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Two-domain synthetic comparison. The original receiver, database schema,
// production writer, and PERF-A gates are not changed or replaced.
const (
	a2HotN       = 3000
	a2HotClients = 32
	a2HotSlots   = 8
	a2HotPool    = 4
)

type a2FairWaiter struct {
	ready   chan struct{}
	granted bool
}

type a2FairGate struct {
	mu     sync.Mutex
	inUse  int
	next   int
	queues [2][]*a2FairWaiter
	peak   int
}

func (g *a2FairGate) dispatch() {
	for g.inUse < a2HotPool {
		b := g.next
		if len(g.queues[b]) == 0 {
			b = 1 - b
		}
		if len(g.queues[b]) == 0 {
			return
		}
		w := g.queues[b][0]
		g.queues[b] = g.queues[b][1:]
		g.inUse++
		g.next = 1 - b
		w.granted = true
		close(w.ready)
	}
}

func (g *a2FairGate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inUse--
	g.dispatch()
}

func (g *a2FairGate) acquire(ctx context.Context, bucket int) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b := bucket - 1
	if b < 0 || b > 1 {
		return nil, errors.New("unknown synthetic domain")
	}
	w := &a2FairWaiter{ready: make(chan struct{})}
	g.mu.Lock()
	if len(g.queues[0])+len(g.queues[1]) >= a2HotSlots {
		g.mu.Unlock()
		return nil, errA2PoolGate
	}
	g.queues[b] = append(g.queues[b], w)
	g.dispatch()
	g.peak = max(g.peak, len(g.queues[0])+len(g.queues[1]))
	g.mu.Unlock()
	select {
	case <-w.ready:
		if err := ctx.Err(); err != nil {
			g.release()
			return nil, err
		}
		return g.release, nil
	case <-ctx.Done():
		g.mu.Lock()
		if w.granted {
			g.inUse--
		} else {
			for i, candidate := range g.queues[b] {
				if candidate == w {
					g.queues[b] = append(g.queues[b][:i], g.queues[b][i+1:]...)
					break
				}
			}
		}
		g.dispatch()
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

type a2HotResult struct {
	kind         string
	elapsed      time.Duration
	queue        time.Duration
	injected     bool
	idleRejected bool
	overBudget   bool
}

func a2HotDo(ctx context.Context, db *pgxpool.Pool, fixed *a2PoolGate, fair *a2FairGate, mode string, e a2Event, inject bool) (r a2HotResult) {
	start := time.Now()
	defer func() {
		r.elapsed = time.Since(start)
		r.overBudget = r.elapsed > ackBudget
	}()
	ctx, cancel := context.WithTimeout(ctx, ackBudget)
	defer cancel()
	var release func()
	var err error
	switch mode {
	case "fixed":
		release, err = fixed.try(e.bucket)
	case "fair":
		release, err = fair.acquire(ctx, e.bucket)
	case "shared":
		release = func() {}
	default:
		r.kind = "error"
		return
	}
	r.queue = time.Since(start)
	if err != nil {
		r.idleRejected = db.Stat().AcquiredConns() < a2HotPool
		if errors.Is(err, errA2PoolGate) {
			r.kind = "gate"
		} else if ctx.Err() != nil {
			r.kind = "deadline"
		} else {
			r.kind = "error"
		}
		return
	}
	defer release()
	conn, err := db.Acquire(ctx)
	if err != nil {
		if ctx.Err() != nil {
			r.kind = "deadline"
		} else {
			r.kind = "error"
		}
		return
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		if ctx.Err() != nil {
			r.kind = "deadline"
		} else {
			r.kind = "error"
		}
		return
	}
	rollback := func() bool {
		cleanup, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		return tx.Rollback(cleanup) == nil
	}
	err = a2Prepare(ctx, tx, false, e)
	if err == nil && inject {
		r.injected = true
		timer := time.NewTimer(a2Hold)
		select {
		case <-timer.C:
		case <-ctx.Done():
			err = ctx.Err()
		}
		timer.Stop()
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if !rollback() {
			r.kind = "unknown"
		} else if errors.Is(err, ErrCapacity) {
			r.kind = "capacity"
		} else if ctx.Err() != nil {
			r.kind = "deadline"
		} else {
			r.kind = "error"
		}
		return
	}
	// Commit failure is UNKNOWN, even if a later receipt read is present.
	if err := tx.Commit(ctx); err != nil {
		r.kind = "unknown"
		return
	}
	r.kind = "ack"
	return
}

func a2HotSetup(t *testing.T, ctx context.Context, p PostgresInbox) {
	t.Helper()
	for _, q := range []string{
		`CREATE TABLE public.perf_a2_app(app integer PRIMARY KEY,active integer NOT NULL CHECK(active>=0))`,
		`CREATE TABLE public.perf_a2_budget(bucket integer PRIMARY KEY,allocated integer NOT NULL CHECK(allocated=10000),
			receipts integer NOT NULL DEFAULT 0,active integer NOT NULL DEFAULT 0,dead integer NOT NULL DEFAULT 0,
			proof_reserved integer NOT NULL DEFAULT 0,proof_used integer NOT NULL DEFAULT 0,
			CHECK(receipts BETWEEN 0 AND allocated),CHECK(active>=0 AND dead>=0 AND active+dead<=allocated),
			CHECK(proof_reserved>=0 AND proof_used>=0 AND proof_reserved+proof_used<=allocated))`,
		`CREATE TABLE public.perf_a2_job(app integer NOT NULL,resource integer NOT NULL,bucket integer NOT NULL,
			generation integer NOT NULL CHECK(generation>0),terminal boolean NOT NULL DEFAULT false,PRIMARY KEY(app,resource))`,
		`CREATE TABLE public.perf_a2_receipt(app integer NOT NULL,resource integer NOT NULL,event integer NOT NULL,bucket integer NOT NULL,PRIMARY KEY(app,resource,event))`,
		`CREATE TABLE public.perf_a2_proof(app integer NOT NULL,resource integer NOT NULL,bucket integer NOT NULL,PRIMARY KEY(app,resource))`,
		`INSERT INTO public.perf_a2_app VALUES(1,0),(2,0)`,
		`INSERT INTO public.perf_a2_budget(bucket,allocated) VALUES(1,10000),(2,10000)`,
	} {
		mustExec(t, ctx, p, q)
	}
	for _, e := range []a2Event{{1, 1, 1, 1}, {1, 1, 2, 1}, {1, 1, 3, 1}, {1, 2, 4, 1}} {
		if err := a2Admit(ctx, p.DB, e); err != nil {
			t.Fatal(err)
		}
	}
}

func a2HotCheck(t *testing.T, ctx context.Context, p PostgresInbox, receipts int) {
	t.Helper()
	assertCount(t, ctx, p, 2, "SELECT count(*) FROM public.perf_a2_budget")
	assertCount(t, ctx, p, 20000, "SELECT sum(allocated)::int FROM public.perf_a2_budget")
	assertCount(t, ctx, p, receipts, "SELECT count(*) FROM public.perf_a2_receipt")
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_budget b WHERE
		b.receipts<>(SELECT count(*) FROM public.perf_a2_receipt r WHERE r.bucket=b.bucket) OR
		b.active<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.bucket=b.bucket AND NOT j.terminal) OR
		b.dead<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.bucket=b.bucket AND j.terminal) OR
		b.proof_reserved<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.bucket=b.bucket AND NOT j.terminal) OR
		b.proof_used<>(SELECT count(*) FROM public.perf_a2_proof o WHERE o.bucket=b.bucket) OR b.proof_used<>b.dead`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_app a WHERE a.active<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.app=a.app AND NOT j.terminal)`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_receipt r LEFT JOIN public.perf_a2_job j USING(app,resource) WHERE j.resource IS NULL OR j.bucket<>r.bucket`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_proof o LEFT JOIN public.perf_a2_job j USING(app,resource) WHERE j.resource IS NULL OR NOT j.terminal OR j.bucket<>o.bucket`)
}


// In each 20-request cycle exactly 4 or 1 requests go to the cold domain.
// New resources share a single application; merge uses pre-seeded resources.
func a2HotRequests(percent int, newJob bool) ([]a2Event, []bool) {
	events := make([]a2Event, a2HotN)
	slow := make([]bool, a2HotN)
	var hot int
	for i := range events {
		bucket := 1
		if i%(100/(100-percent)) == 0 {
			bucket = 2
		}
		resource := 100*bucket + i%31
		if newJob {
			resource = 10000 + i
		}
		events[i] = a2Event{1, bucket, resource, 1000 + i}
		if bucket == 1 {
			hot++
			slow[i] = hot%20 == 0
		}
	}
	return events, slow
}

func a2HotReconcile(t *testing.T, ctx context.Context, p PostgresInbox, events []a2Event, results []a2HotResult, seeds []a2Event) {
	t.Helper()
	expected := make(map[a2Event]bool, len(seeds)+len(events))
	for _, e := range seeds {
		expected[e] = true
	}
	for i, r := range results {
		if r.kind == "ack" {
			expected[events[i]] = true
		}
	}
	a2HotCheck(t, ctx, p, len(expected))
	rows, err := p.DB.Query(ctx, "SELECT app,bucket,resource,event FROM public.perf_a2_receipt")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var e a2Event
		if err := rows.Scan(&e.app, &e.bucket, &e.resource, &e.event); err != nil {
			t.Fatal(err)
		}
		if !expected[e] {
			t.Errorf("A2 unconfirmed or unexpected receipt: %+v", e)
		}
		delete(expected, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(expected) != 0 {
		t.Errorf("A2 missing confirmed receipts: %d", len(expected))
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_job j WHERE
		j.terminal OR j.generation<>(SELECT count(*) FROM public.perf_a2_receipt r
		WHERE r.app=j.app AND r.resource=j.resource AND r.bucket=j.bucket)`)
}

func a2HotReport(t *testing.T, name string, events []a2Event, results []a2HotResult, slow []bool) {
	t.Helper()
	for b := 1; b <= 2; b++ {
		counts := make(map[string]int)
		var offered, injectionOffered, injected, idleRejected, overBudget int
		var ack, queue []time.Duration
		for i, e := range events {
			if e.bucket != b {
				continue
			}
			offered++
			r := results[i]
			counts[r.kind]++
			if slow[i] {
				injectionOffered++
			}
			if r.injected {
				injected++
			}
			if r.idleRejected {
				idleRejected++
			}
			if r.overBudget {
				overBudget++
			}
			if r.kind == "ack" {
				ack = append(ack, r.elapsed)
			}
			if r.queue > 0 {
				queue = append(queue, r.queue)
			}
		}
		t.Logf("A2 hot_case=%s bucket=%d offered=%d ack=%d slot=%d gate=%d deadline=%d capacity=%d unknown=%d client_drop=%d error=%d idle_reject=%d injection_offered=%d injected=%d over_budget=%d ack_latency=(%s) gate_wait=(%s)",
			name, b, offered, counts["ack"], counts["slot"], counts["gate"], counts["deadline"], counts["capacity"], counts["unknown"], counts["client_drop"], counts["error"], idleRejected, injectionOffered, injected, overBudget, perfLatency(ack), perfLatency(queue))
		if counts["ack"]+counts["slot"]+counts["gate"]+counts["deadline"]+counts["capacity"]+counts["unknown"]+counts["client_drop"]+counts["error"] != offered ||
			counts["unknown"] != 0 || counts["client_drop"] != 0 || counts["error"] != 0 || counts["capacity"] != 0 {
			t.Error("A2 Hot safety/accounting failed; retain this round")
		}
	}
}

func TestPERFB1A292A2HotFairness(t *testing.T) {
	if os.Getenv("WH_PERF_292_A2_HOT") != "1" {
		t.Skip("explicit isolated #292-A2 hot cohort required")
	}
	perfRequireIsolation(t)
	for _, percent := range []int{80, 95} {
		for _, kind := range []string{"merge", "new"} {
			for _, mode := range []string{"shared", "fixed", "fair"} {
				name := fmt.Sprintf("hot%d_%s_%s", percent, kind, mode)
				t.Run(name, func(t *testing.T) {
					ctx, p := testDatabase(t)
					cfg := p.DB.Config()
					cfg.MaxConns = a2HotPool
					db, err := pgxpool.NewWithConfig(ctx, cfg)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(db.Close)
					p.DB.Close()
					p.DB = db
					t.Cleanup(func() {
						mustExec(t, ctx, p, "DROP TABLE IF EXISTS public.perf_a2_proof,public.perf_a2_receipt,public.perf_a2_job,public.perf_a2_budget,public.perf_a2_app")
					})
					var version int
					var fsync, commit, pages string
					if err := db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int,current_setting('fsync'),current_setting('synchronous_commit'),current_setting('full_page_writes')").Scan(&version, &fsync, &commit, &pages); err != nil {
						t.Fatal(err)
					}
					if version/10000 != 17 || fsync != "on" || commit != "on" || pages != "on" || ackBudget != 400*time.Millisecond || queueCapacity != 20000 || db.Config().MaxConns != 4 {
						t.Fatal("A2 hot frozen configuration mismatch")
					}
					a2HotSetup(t, ctx, p)
					seeds := []a2Event{{1, 1, 1, 1}, {1, 1, 2, 1}, {1, 1, 3, 1}, {1, 2, 4, 1}}
					if kind == "merge" {
						for b := 1; b <= 2; b++ {
							for i := 0; i < 31; i++ {
								e := a2Event{1, b, 100*b + i, 1}
								if err := a2Admit(ctx, db, e); err != nil {
									t.Fatal(err)
								}
								seeds = append(seeds, e)
							}
						}
					}
					a2HotCheck(t, ctx, p, len(seeds))
					t.Logf("A2 hot_config=%s pg=%d pool=4 slots=8 clients=32 budget=%s rate=100 duration=30s total_capacity=20000 injection_hold=%s", name, version, ackBudget, a2Hold)
					events, slow := a2HotRequests(percent, kind == "new")
					results := make([]a2HotResult, len(events))
					fixed, fair := newA2PoolGate(), &a2FairGate{}
					clients, slots := make(chan struct{}, a2HotClients), make(chan struct{}, a2HotSlots)
					var wg sync.WaitGroup
					before := db.Stat()
					start := time.Now()
					for i, e := range events {
						if wait := time.Until(start.Add(time.Duration(i) * 10 * time.Millisecond)); wait > 0 {
							time.Sleep(wait)
						}
						select {
						case clients <- struct{}{}:
						default:
							results[i].kind = "client_drop"
							continue
						}
						wg.Add(1)
						go func() {
							defer wg.Done()
							defer func() { <-clients }()
							select {
							case slots <- struct{}{}:
								defer func() { <-slots }()
							default:
								results[i] = a2HotResult{kind: "slot", idleRejected: db.Stat().AcquiredConns() < a2HotPool}
								return
							}
							results[i] = a2HotDo(ctx, db, fixed, fair, mode, e, slow[i])
						}()
					}
					launch := time.Since(start)
					wg.Wait()
					after := db.Stat()
					if len(clients) != 0 || len(slots) != 0 || len(fixed.hot) != 0 || len(fixed.cold) != 0 ||
						fair.inUse != 0 || len(fair.queues[0])+len(fair.queues[1]) != 0 || after.AcquiredConns() != 0 {
						t.Error("A2 hot leaked workload resources")
					}
					a2HotReport(t, name, events, results, slow)
					a2HotReconcile(t, ctx, p, events, results, seeds)
					var hotUsed, coldUsed int
					if err := db.QueryRow(ctx, "SELECT max(receipts) FILTER (WHERE bucket=1),max(receipts) FILTER (WHERE bucket=2) FROM public.perf_a2_budget").Scan(&hotUsed, &coldUsed); err != nil {
						t.Fatal(err)
					}
					t.Logf("A2 hot_summary=%s launch=%s drain=%s pool_acquire_delta=%s empty_delta=%d fair_queue_peak=%d hot_receipts=%d cold_receipts=%d allocated_each=10000 exact_receipt_job_app_ledger=CHECKED permit_release=CHECKED",
						name, launch, time.Since(start), after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount(), fair.peak, hotUsed, coldUsed)
				})
			}
		}
	}
}
