package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type a25Result struct {
	a2HotResult
	acquire, begin, prepare, hold, commit time.Duration
}

func a25Do(ctx context.Context, db *pgxpool.Pool, fair *a2FairGate, gate *a25Gate, mode, kind string, e a2Event, inject bool) (r a25Result) {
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
	case "fair":
		release, err = fair.acquire(ctx, e.bucket)
	case "global", "domain":
		release, err = gate.acquire(ctx, a25Mask(mode, kind, e))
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
	phase := time.Now()
	conn, err := db.Acquire(ctx)
	r.acquire = time.Since(phase)
	if err != nil {
		if ctx.Err() != nil {
			r.kind = "deadline"
		} else {
			r.kind = "error"
		}
		return
	}
	defer conn.Release()
	phase = time.Now()
	tx, err := conn.Begin(ctx)
	r.begin = time.Since(phase)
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
	phase = time.Now()
	err = a2Prepare(ctx, tx, false, e)
	r.prepare = time.Since(phase)
	if err == nil && inject {
		r.injected = true
		phase = time.Now()
		timer := time.NewTimer(a2Hold)
		select {
		case <-timer.C:
		case <-ctx.Done():
			err = ctx.Err()
		}
		timer.Stop()
		r.hold = time.Since(phase)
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
	phase = time.Now()
	err = tx.Commit(ctx)
	r.commit = time.Since(phase)
	if err != nil {
		r.kind = "unknown"
		return
	}
	r.kind = "ack"
	return
}

type a25Observation struct {
	raw      bytes.Buffer
	samples  int
	failures int
	rows     int
	peak     int
	counts   map[string]int
}

func a25Observe(ctx context.Context, conn *pgx.Conn, db *pgxpool.Pool, stop <-chan struct{}, done chan<- a25Observation) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	o := a25Observation{counts: make(map[string]int)}
	o.raw.WriteString("sample,elapsed_ns,acquired,pid,wait_type,wait_event,blockers,class\n")
	start := time.Now()
	defer func() { done <- o }()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if o.samples >= 4000 {
				o.failures++
				return
			}
			o.samples++
			at := time.Since(start).Nanoseconds()
			acquired := db.Stat().AcquiredConns()
			o.peak = max(o.peak, int(acquired))
			qctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			rows, err := conn.Query(qctx, `SELECT pid,coalesce(wait_event_type,''),coalesce(wait_event,''),coalesce(array_to_string(pg_blocking_pids(pid),';'),'')
				FROM pg_stat_activity WHERE application_name='a25-workload' AND backend_type='client backend' ORDER BY pid`)
			if err != nil {
				o.failures++
				cancel()
				continue
			}
			n := 0
			for rows.Next() {
				var pid int32
				var kind, event, blockers string
				if err := rows.Scan(&pid, &kind, &event, &blockers); err != nil {
					o.failures++
					break
				}
				class := a25Class(kind, event)
				o.counts[class]++
				n++
				o.rows++
				fmt.Fprintf(&o.raw, "%d,%d,%d,%d,%s,%s,%s,%s\n", o.samples, at, acquired, pid, kind, event, blockers, class)
			}
			if rows.Err() != nil {
				o.failures++
			}
			rows.Close()
			cancel()
			if n == 0 {
				fmt.Fprintf(&o.raw, "%d,%d,%d,0,,,,empty\n", o.samples, at, acquired)
			}
		}
	}
}

func a25SaveObservation(t *testing.T, name string, o a25Observation) {
	t.Helper()
	dir := os.Getenv("A25_RAW_DIR")
	if dir == "" {
		t.Fatal("A2.5 raw evidence destination missing")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := o.raw.Bytes()
	if err := os.WriteFile(filepath.Join(dir, name+"-observer.csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A25 observer_case=%s samples=%d pid_rows=%d errors=%d pool_peak=%d wal_sync=%d wal_write=%d other_io=%d lock=%d lwlock=%d other=%d sha256=%x",
		name, o.samples, o.rows, o.failures, o.peak, o.counts["wal_sync"], o.counts["wal_write"], o.counts["other_io"], o.counts["lock"], o.counts["lwlock"], o.counts["other"], sha256.Sum256(data))
	if o.samples < 2000 || o.samples > 4000 || o.failures != 0 || o.peak > a2HotPool || o.rows > o.samples*a2HotPool {
		t.Error("A2.5 observer coverage or bound failed")
	}
}

func a25Report(t *testing.T, name string, events []a2Event, results []a25Result, slow []bool, lag []time.Duration, admitted []bool, entry []time.Duration) {
	t.Helper()
	var raw bytes.Buffer
	raw.WriteString("index,bucket,result,admitted,elapsed_ns,pool_gate_ns,entry_ns,launch_lag_ns,injection_selected,injected,idle_reject,over_budget,app,resource,event,acquire_ns,begin_ns,prepare_ns,hold_ns,commit_ns\n")
	for i, r := range results {
		fmt.Fprintf(&raw, "%d,%d,%s,%t,%d,%d,%d,%d,%t,%t,%t,%t,%d,%d,%d,%d,%d,%d,%d,%d\n", i, events[i].bucket, r.kind, admitted[i], r.elapsed.Nanoseconds(), r.queue.Nanoseconds(), entry[i].Nanoseconds(), lag[i].Nanoseconds(), slow[i], r.injected, r.idleRejected, r.overBudget, events[i].app, events[i].resource, events[i].event, r.acquire.Nanoseconds(), r.begin.Nanoseconds(), r.prepare.Nanoseconds(), r.hold.Nanoseconds(), r.commit.Nanoseconds())
	}
	data := raw.Bytes()
	dir := os.Getenv("A25_RAW_DIR")
	if dir == "" {
		t.Fatal("A2.5 raw evidence destination missing")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A25 raw_case=%s rows=%d sha256=%x", name, len(results), sha256.Sum256(data))
	for b := 1; b <= 2; b++ {
		counts := make(map[string]int)
		var offered, selected, injected, idleReject, overBudget, ackOverBudget int
		var ack, wait, launchLag, acquire, prepare, commit []int64
		for i, e := range events {
			if e.bucket != b {
				continue
			}
			offered++
			r := results[i]
			counts[r.kind]++
			if slow[i] {
				selected++
			}
			if r.injected {
				injected++
			}
			if r.idleRejected {
				idleReject++
			}
			if r.overBudget {
				overBudget++
			}
			if r.kind == "ack" {
				ack = append(ack, r.elapsed.Nanoseconds())
				if r.overBudget {
					ackOverBudget++
				}
			}
			if admitted[i] {
				wait = append(wait, r.queue.Nanoseconds())
				if r.acquire > 0 {
					acquire = append(acquire, r.acquire.Nanoseconds())
				}
				if r.prepare > 0 {
					prepare = append(prepare, r.prepare.Nanoseconds())
				}
				if r.commit > 0 {
					commit = append(commit, r.commit.Nanoseconds())
				}
			}
			launchLag = append(launchLag, lag[i].Nanoseconds())
		}
		t.Logf("A25 hot_case=%s bucket=%d offered=%d ack=%d slot=%d gate=%d deadline=%d capacity=%d unknown=%d client_drop=%d error=%d idle_reject=%d injection_offered=%d injected=%d over_budget=%d ack_over_budget=%d ack_latency=(%s) gate_wait=(%s) launch_lag=(%s) acquire=(%s) prepare=(%s) commit=(%s)",
			name, b, offered, counts["ack"], counts["slot"], counts["gate"], counts["deadline"], counts["capacity"], counts["unknown"], counts["client_drop"], counts["error"], idleReject, selected, injected, overBudget, ackOverBudget, a24Latency(t, ack), a24Latency(t, wait), a24Latency(t, launchLag), a24Latency(t, acquire), a24Latency(t, prepare), a24Latency(t, commit))
		if counts["ack"]+counts["slot"]+counts["gate"]+counts["deadline"]+counts["capacity"]+counts["unknown"]+counts["client_drop"]+counts["error"] != offered ||
			counts["unknown"] != 0 || counts["client_drop"] != 0 || counts["error"] != 0 || counts["capacity"] != 0 || ackOverBudget != 0 {
			t.Error("A2.5 safety/accounting failed; retain raw round")
		}
	}
}

func TestPERFB1A292A25ContentionHot(t *testing.T) {
	if os.Getenv("WH_PERF_292_A25") != "1" {
		t.Skip("explicit isolated #292-A2.5 cohort required")
	}
	perfRequireIsolation(t)
	seed, err := strconv.ParseInt(os.Getenv("A25_SEED"), 10, 64)
	if err != nil || (seed != 29251 && seed != 29252) {
		t.Fatal("A2.5 seed not pre-registered")
	}
	modes := []string{"fair", "global", "domain"}
	if seed == 29252 {
		slices.Reverse(modes)
	}
	for _, percent := range []int{80, 95} {
		for _, kind := range []string{"merge", "new", "cross"} {
			for _, mode := range modes {
				name := fmt.Sprintf("hot%d_%s_%s", percent, kind, mode)
				t.Run(name, func(t *testing.T) {
					ctx, p := testDatabase(t)
					cfg := p.DB.Config()
					cfg.MaxConns = a2HotPool
					if cfg.ConnConfig.RuntimeParams == nil {
						cfg.ConnConfig.RuntimeParams = make(map[string]string)
					}
					cfg.ConnConfig.RuntimeParams["application_name"] = "a25-workload"
					cfg.ConnConfig.RuntimeParams["track_wal_io_timing"] = "on"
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
					var fsync, commit, pages, walTiming string
					if err := db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int,current_setting('fsync'),current_setting('synchronous_commit'),current_setting('full_page_writes'),current_setting('track_wal_io_timing')").Scan(&version, &fsync, &commit, &pages, &walTiming); err != nil {
						t.Fatal(err)
					}
					if version/10000 != 17 || fsync != "on" || commit != "on" || pages != "on" || walTiming != "on" || ackBudget != 400*time.Millisecond || queueCapacity != 20000 || db.Config().MaxConns != 4 {
						t.Fatal("A2.5 frozen configuration mismatch")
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
					t.Logf("A25 hot_config=%s pg=%d pool=4 slots=8 clients=32 budget=%s rate=100 duration=30s total_capacity=20000 injection_hold=%s seed=%d wal_timing=%s", name, version, ackBudget, a2Hold, seed, walTiming)
					events, slow := a25Requests(seed, percent, kind)
					results := make([]a25Result, len(events))
					lag, entry := make([]time.Duration, len(events)), make([]time.Duration, len(events))
					admitted := make([]bool, len(events))
					ingress, fair, gate := &a24Ingress{}, &a2FairGate{}, &a25Gate{}
					clients := make(chan struct{}, a2HotClients)
					var wg sync.WaitGroup
					stop, sampleDone := make(chan struct{}), make(chan a24PoolSamples, 1)
					observerConfig := cfg.ConnConfig.Copy()
					observerConfig.RuntimeParams["application_name"] = "a25-observer"
					observer, err := pgx.ConnectConfig(ctx, observerConfig)
					if err != nil {
						t.Fatal(err)
					}
					defer observer.Close(context.Background())
					if _, err := observer.Exec(ctx, "SET default_transaction_read_only=on"); err != nil {
						t.Fatal(err)
					}
					obsDone := make(chan a25Observation, 1)
					go a24SamplePool(db, stop, sampleDone)
					go a25Observe(ctx, observer, db, stop, obsDone)
					before := db.Stat()
					start := time.Now()
					for i, e := range events {
						scheduled := start.Add(time.Duration(i) * 10 * time.Millisecond)
						if wait := time.Until(scheduled); wait > 0 {
							time.Sleep(wait)
						}
						select {
						case clients <- struct{}{}:
						default:
							lag[i] = time.Since(scheduled)
							results[i].kind = "client_drop"
							continue
						}
						wg.Add(1)
						go func() {
							defer wg.Done()
							defer func() { <-clients }()
							begin := time.Now()
							lag[i] = begin.Sub(scheduled)
							requestCtx, cancel := context.WithTimeout(ctx, ackBudget)
							defer cancel()
							release, err := ingress.try(requestCtx, e.bucket)
							entry[i] = time.Since(begin)
							if err != nil {
								reason := "error"
								if errors.Is(err, errA24IngressFull) {
									reason = "slot"
								} else if requestCtx.Err() != nil {
									reason = "deadline"
								}
								results[i] = a25Result{a2HotResult: a2HotResult{kind: reason, elapsed: time.Since(begin), idleRejected: db.Stat().AcquiredConns() < a2HotPool}}
								return
							}
							admitted[i] = true
							r := a25Do(requestCtx, db, fair, gate, mode, kind, e, slow[i])
							release()
							r.elapsed = time.Since(begin)
							r.overBudget = r.elapsed > ackBudget
							results[i] = r
						}()
					}
					launch := time.Since(start)
					wg.Wait()
					drain := time.Since(start)
					close(stop)
					sampled := <-sampleDone
					observed := <-obsDone
					a25SaveObservation(t, name, observed)
					after := db.Stat()
					if len(clients) != 0 || ingress.used != [2]int{} || ingress.total > a2HotSlots ||
						gate.active != 0 || gate.used != 0 || len(gate.queue) != 0 || gate.peak > a2HotSlots ||
						fair.inUse != 0 || len(fair.queues[0])+len(fair.queues[1]) != 0 || after.AcquiredConns() != 0 ||
						sampled.n < 2500 || sampled.peak > a2HotPool {
						t.Error("A2.5 ingress/pool bound, sampling or release failure")
					}
					a25Report(t, name, events, results, slow, lag, admitted, entry)
					plain := make([]a2HotResult, len(results))
					for i := range results {
						plain[i] = results[i].a2HotResult
					}
					a2HotReconcile(t, ctx, p, events, plain, seeds)
					var hotUsed, coldUsed int
					if err := db.QueryRow(ctx, "SELECT max(receipts) FILTER (WHERE bucket=1),max(receipts) FILTER (WHERE bucket=2) FROM public.perf_a2_budget").Scan(&hotUsed, &coldUsed); err != nil {
						t.Fatal(err)
					}
					t.Logf("A25 hot_summary=%s launch=%s drain=%s entry_peak=%d hot_peak=%d cold_peak=%d pool_samples=%d pool_sum=%d pool_peak=%d fair_queue_peak=%d domain_wait_peak=%d domain_active_peak=%d pool_acquire_delta=%s empty_delta=%d hot_receipts=%d cold_receipts=%d allocated_each=10000 exact_receipt_job_app_ledger=CHECKED permit_release=CHECKED",
						name, launch, drain, ingress.total, ingress.peak[0], ingress.peak[1], sampled.n, sampled.sum, sampled.peak, fair.peak, gate.peak, gate.activePeak, after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount(), hotUsed, coldUsed)
				})
			}
		}
	}
}

func TestPERFB1A292A25PGTopology(t *testing.T) {
	if os.Getenv("WH_PERF_292_A25") != "1" {
		t.Skip("explicit isolated #292-A2.5 topology required")
	}
	perfRequireIsolation(t)
	for _, tc := range []struct {
		name, mode, kind  string
		leader, hot, cold a2Event
		independent       bool
	}{
		{"global", "global", "merge", a2Event{1, 1, 1, 2}, a2Event{1, 1, 2, 2}, a2Event{1, 2, 4, 2}, false},
		{"merge", "domain", "merge", a2Event{1, 1, 1, 2}, a2Event{1, 1, 2, 2}, a2Event{1, 2, 4, 2}, true},
		{"same_app", "domain", "new", a2Event{1, 1, 100, 1}, a2Event{1, 1, 101, 1}, a2Event{1, 2, 102, 1}, false},
		{"cross_app", "domain", "cross", a2Event{1, 1, 100, 1}, a2Event{1, 1, 101, 1}, a2Event{2, 2, 102, 1}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			a2Setup(t, ctx, p)
			observer, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close(context.Background())
			if _, err := observer.Exec(ctx, "SET default_transaction_read_only=on"); err != nil {
				t.Fatal(err)
			}
			g := &a25Gate{}
			holdCtx, cancel := context.WithTimeout(ctx, ackBudget)
			defer cancel()
			leaderRelease, err := g.acquire(holdCtx, a25Mask(tc.mode, tc.kind, tc.leader))
			if err != nil {
				t.Fatal(err)
			}
			defer leaderRelease()
			conn, err := db.Acquire(holdCtx)
			if err != nil {
				t.Fatal(err)
			}
			var tx pgx.Tx
			var wg sync.WaitGroup
			defer func() {
				cancel()
				if conn != nil {
					if tx != nil {
						_ = tx.Rollback(context.Background())
					}
					conn.Release()
					leaderRelease()
				}
				wg.Wait()
			}()
			tx, err = conn.Begin(holdCtx)
			if err != nil {
				t.Fatal(err)
			}
			if err := a2Prepare(holdCtx, tx, false, tc.leader); err != nil {
				t.Fatal(err)
			}
			prepared := time.Now()
			start := func(e a2Event) <-chan a25Result {
				done := make(chan a25Result, 1)
				wg.Add(1)
				go func() {
					defer wg.Done()
					done <- a25Do(ctx, db, nil, g, tc.mode, tc.kind, e, false)
				}()
				return done
			}
			waitQueued := func(n int) {
				t.Helper()
				for {
					g.mu.Lock()
					queued := len(g.queue)
					g.mu.Unlock()
					if queued == n {
						return
					}
					select {
					case <-holdCtx.Done():
						t.Fatalf("A2.5 queued=%d want=%d", queued, n)
					case <-time.After(time.Millisecond):
					}
				}
			}
			get := func(done <-chan a25Result) a25Result {
				t.Helper()
				select {
				case r := <-done:
					if r.kind != "ack" || r.overBudget {
						t.Fatalf("A2.5 topology outcome=%+v", r)
					}
					return r
				case <-holdCtx.Done():
					t.Fatal("A2.5 topology deadline")
					return a25Result{}
				}
			}
			hotDone := start(tc.hot)
			waitQueued(1)
			if db.Stat().AcquiredConns() != 1 {
				t.Fatal("A2.5 same-key waiter occupied a second connection")
			}
			a2Visible(t, holdCtx, observer, tc.hot, false)
			coldDone := start(tc.cold)
			var cold a25Result
			if tc.independent {
				cold = get(coldDone)
				a2Visible(t, holdCtx, observer, tc.cold, true)
				a2Visible(t, holdCtx, observer, tc.leader, false)
			} else {
				waitQueued(2)
				if db.Stat().AcquiredConns() != 1 {
					t.Fatal("A2.5 conflicting cross-bucket waiter acquired a connection")
				}
				a2Visible(t, holdCtx, observer, tc.cold, false)
			}
			if wait := time.Until(prepared.Add(a2Hold)); wait > 0 {
				time.Sleep(wait)
			}
			held := time.Since(prepared)
			if err := tx.Commit(holdCtx); err != nil {
				t.Fatal(err)
			}
			conn.Release()
			conn = nil
			leaderRelease()
			_ = get(hotDone)
			if !tc.independent {
				cold = get(coldDone)
			}
			wg.Wait()
			a2Visible(t, ctx, observer, tc.leader, true)
			a2Visible(t, ctx, observer, tc.hot, true)
			a2Visible(t, ctx, observer, tc.cold, true)
			a2Check(t, ctx, p, 7)
			if g.active != 0 || g.used != 0 || len(g.queue) != 0 || db.Stat().AcquiredConns() != 0 {
				t.Fatal("A2.5 topology resources leaked")
			}
			t.Logf("A25 pg_case=%s independent=%t hold=%s cold_elapsed=%s conflicting_waiters_pre_acquire=PASS exact_ledger=PASS confirmed=3 unknown=0", tc.name, tc.independent, held, cold.elapsed)
		})
	}
}
