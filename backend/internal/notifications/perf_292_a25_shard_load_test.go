package notifications

import (
	"context"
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

func TestPERFB1A292A25E2Hot(t *testing.T) {
	if os.Getenv("WH_PERF_292_A25E2") != "1" {
		t.Skip("explicit isolated #292-A2.5-E2 cohort required")
	}
	perfRequireIsolation(t)
	seed, err := strconv.ParseInt(os.Getenv("A25_SEED"), 10, 64)
	if err != nil || (seed != 29251 && seed != 29252) {
		t.Fatal("A2.5-E2 seed not pre-registered")
	}
	modes := []string{"scalar", "shard"}
	backgrounds := []string{"pure", "mixed"}
	if seed == 29252 {
		slices.Reverse(modes)
		slices.Reverse(backgrounds)
	}
	for _, percent := range []int{80, 95} {
		for _, background := range backgrounds {
			for _, mode := range modes {
				name := fmt.Sprintf("hot%d_%s_%s", percent, background, mode)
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
						mustExec(t, ctx, p, "DROP TABLE IF EXISTS public.perf_a25e_shard,public.perf_a2_proof,public.perf_a2_receipt,public.perf_a2_job,public.perf_a2_budget,public.perf_a2_app")
					})
					var version int
					var fsync, commit, pages, walTiming string
					if err := db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int,current_setting('fsync'),current_setting('synchronous_commit'),current_setting('full_page_writes'),current_setting('track_wal_io_timing')").Scan(&version, &fsync, &commit, &pages, &walTiming); err != nil {
						t.Fatal(err)
					}
					if version/10000 != 17 || fsync != "on" || commit != "on" || pages != "on" || walTiming != "on" || ackBudget != 400*time.Millisecond || queueCapacity != 20000 || db.Config().MaxConns != 4 {
						t.Fatal("A2.5-E2 frozen configuration mismatch")
					}
					if mode == "shard" {
						a25ESetup(t, ctx, p, false)
						a25ECheck(t, ctx, p, 4, 4, 20000)
					} else {
						a2HotSetup(t, ctx, p)
						a2HotCheck(t, ctx, p, 4)
					}
					seeds := []a2Event{{1, 1, 1, 1}, {1, 1, 2, 1}, {1, 1, 3, 1}, {1, 2, 4, 1}}
					t.Logf("A25 hot_config=%s pg=%d pool=4 slots=8 clients=32 budget=%s rate=100 duration=30s total_capacity=20000 injection_hold=%s seed=%d wal_timing=%s", name, version, ackBudget, a2Hold, seed, walTiming)
					events, slow := a25Requests(seed, percent, "new")
					results := make([]a25Result, len(events))
					lag, entry := make([]time.Duration, len(events)), make([]time.Duration, len(events))
					admitted := make([]bool, len(events))
					gate := &a25CGate{}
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
					backgroundDone := make(chan []a25E2Background, 1)
					go a25E2BackgroundRun(ctx, db, mode, start, background == "mixed", backgroundDone)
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
							r, accepted, entryTime := a25E2Request(requestCtx, db, gate, mode, e, slow[i])
							admitted[i], entry[i] = accepted, entryTime
							r.elapsed = time.Since(begin)
							r.overBudget = r.elapsed > ackBudget
							results[i] = r
						}()
					}
					launch := time.Since(start)
					wg.Wait()
					backgroundResults := <-backgroundDone
					drain := time.Since(start)
					close(stop)
					sampled := <-sampleDone
					observed := <-obsDone
					a25SaveObservation(t, name, observed)
					after := db.Stat()
					a25CState(t, gate, 0, 0)
					if len(clients) != 0 || gate.peak > a2HotSlots || gate.activePeak > 2 ||
						after.AcquiredConns() != 0 || sampled.n < 2500 || sampled.peak > a2HotPool {
						t.Error("A2.5-E2 lifecycle/pool bound, sampling or release failure")
					}
					if mode == "scalar" && gate.activePeak > 1 {
						t.Error("A2.5-E2 scalar guard allowed concurrent same-app execution")
					}
					a25Report(t, name, events, results, slow, lag, admitted, entry)
					backgroundConfirmed := a25E2SaveBackground(t, name, background == "mixed", backgroundResults)
					seeds = append(seeds, backgroundConfirmed...)
					a25E2Reconcile(t, ctx, p, mode, events, results, seeds)
					var hotUsed, coldUsed int
					if err := db.QueryRow(ctx, "SELECT max(receipts) FILTER (WHERE bucket=1),max(receipts) FILTER (WHERE bucket=2) FROM public.perf_a2_budget").Scan(&hotUsed, &coldUsed); err != nil {
						t.Fatal(err)
					}
					t.Logf("A25 hot_summary=%s launch=%s drain=%s entry_peak=%d hot_peak=%d cold_peak=%d pool_samples=%d pool_sum=%d pool_peak=%d domain_wait_peak=%d domain_active_peak=%d pool_acquire_delta=%s empty_delta=%d hot_receipts=%d cold_receipts=%d allocated_each=10000 exact_receipt_job_app_ledger=CHECKED permit_release=CHECKED",
						name, launch, drain, gate.peak, gate.domainPeak[0], gate.domainPeak[1], sampled.n, sampled.sum, sampled.peak, gate.waitPeak, gate.activePeak, after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount(), hotUsed, coldUsed)
				})
			}
		}
	}
}
