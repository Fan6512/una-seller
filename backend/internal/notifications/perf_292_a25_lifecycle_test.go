package notifications

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Both modes share exactly the same transaction path and deadline.
func a25CExecute(ctx context.Context, db *pgxpool.Pool, e a2Event, inject bool) (r a25Result) {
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

func a25CRequest(ctx context.Context, db *pgxpool.Pool, ingress *a24Ingress, baseline *a25Gate, unified *a25CGate, mode, kind string, e a2Event, inject bool) (r a25Result, admitted bool, entry time.Duration) {
	start := time.Now()
	var release func()
	var err error
	mask := a25Mask("domain", kind, e)
	switch mode {
	case "baseline":
		var slot func()
		slot, err = ingress.try(ctx, e.bucket)
		entry = time.Since(start)
		if err == nil {
			admitted = true
			defer slot()
			release, err = baseline.acquire(ctx, mask)
		}
	case "unified":
		var w *a25CWaiter
		w, err = unified.join(ctx, e.bucket, mask)
		entry = time.Since(start)
		if err == nil {
			admitted = true
			release, err = unified.wait(ctx, w)
		}
	default:
		err = errors.New("A2.5-C invalid mode")
	}
	wait := time.Since(start) - entry
	if err != nil {
		r.queue = wait
		r.idleRejected = db.Stat().AcquiredConns() < a2HotPool
		switch {
		case errors.Is(err, errA24IngressFull):
			r.kind = "slot"
		case errors.Is(err, errA2PoolGate):
			r.kind = "gate"
		case ctx.Err() != nil:
			r.kind = "deadline"
		default:
			r.kind = "error"
		}
		return
	}
	defer release()
	r = a25CExecute(ctx, db, e, inject)
	r.queue = wait
	return
}

func TestPERFB1A292A25CLifecycleHot(t *testing.T) {
	if os.Getenv("WH_PERF_292_A25C") != "1" {
		t.Skip("explicit isolated #292-A2.5-C cohort required")
	}
	perfRequireIsolation(t)
	seed, err := strconv.ParseInt(os.Getenv("A25_SEED"), 10, 64)
	if err != nil || (seed != 29251 && seed != 29252) {
		t.Fatal("A2.5-C seed not pre-registered")
	}
	modes := []string{"baseline", "unified"}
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
						t.Fatal("A2.5-C frozen configuration mismatch")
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
					ingress, baseline, unified := &a24Ingress{}, &a25Gate{}, &a25CGate{}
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
							r, accepted, entryTime := a25CRequest(requestCtx, db, ingress, baseline, unified, mode, kind, e, slow[i])
							admitted[i], entry[i] = accepted, entryTime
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
						baseline.active != 0 || baseline.used != 0 || len(baseline.queue) != 0 || baseline.peak > a2HotSlots ||
						unified.active != 0 || unified.used != 0 || unified.total != 0 || unified.counts != [2]int{} ||
						len(unified.queues[0])+len(unified.queues[1]) != 0 || unified.peak > a2HotSlots || unified.activePeak > a2HotPool ||
						after.AcquiredConns() != 0 || sampled.n < 2500 || sampled.peak > a2HotPool {
						t.Error("A2.5-C lifecycle/pool bound, sampling or release failure")
					}
					a25CState(t, unified, 0, 0)
					entryPeak, hotPeak, coldPeak := ingress.total, ingress.peak[0], ingress.peak[1]
					waitPeak, activePeak := baseline.peak, baseline.activePeak
					if mode == "unified" {
						entryPeak, hotPeak, coldPeak = unified.peak, unified.domainPeak[0], unified.domainPeak[1]
						waitPeak, activePeak = unified.waitPeak, unified.activePeak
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
					t.Logf("A25 hot_summary=%s launch=%s drain=%s entry_peak=%d hot_peak=%d cold_peak=%d pool_samples=%d pool_sum=%d pool_peak=%d domain_wait_peak=%d domain_active_peak=%d pool_acquire_delta=%s empty_delta=%d hot_receipts=%d cold_receipts=%d allocated_each=10000 exact_receipt_job_app_ledger=CHECKED permit_release=CHECKED",
						name, launch, drain, entryPeak, hotPeak, coldPeak, sampled.n, sampled.sum, sampled.peak, waitPeak, activePeak, after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount(), hotUsed, coldUsed)
				})
			}
		}
	}
}
