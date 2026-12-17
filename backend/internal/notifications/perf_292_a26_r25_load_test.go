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

func TestPERFB1A292A26R25Hot(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26R25") != "1" {
		t.Skip("explicit isolated A2.6-R2.5 required")
	}
	perfRequireIsolation(t)
	seed, err := strconv.ParseInt(os.Getenv("A25_SEED"), 10, 64)
	if err != nil || (seed != 29291 && seed != 29292) {
		t.Fatal("R25 seed not pre-registered")
	}
	front, frontLock := a26F4Policy("reuse", "webhook")
	backPolicy, backLock := a26F4Policy("reuse", "replay")
	if !front.valid() || !backPolicy.valid() {
		t.Fatal("F4 frozen policy invalid")
	}
	t.Logf("A26F4 frozen_policy foreground_acquire=%s foreground_prepare=%s commit_reserve=%s ack_reserve=%s foreground_lock=%s background_acquire=%s background_prepare=%s background_lock=%s", front.acquire, front.prepare, front.commit, front.ack, frontLock, backPolicy.acquire, backPolicy.prepare, backLock)
	t.Logf("A26R25 frozen_estimate acquire=%s prepare=%s grant_cutoff=%s", a26R1AcquireEstimate, a26R1PrepareEstimate, ackBudget-a26R1Reserve(*front, true))
	percents := []int{80, 95}
	backgrounds := []string{"pure", "mixed"}
	modes := []string{"control", "r1", "compact"}
	var total, cold [3]int
	if seed == 29292 {
		slices.Reverse(percents)
		slices.Reverse(backgrounds)
		slices.Reverse(modes)
	}
	for _, percent := range percents {
		for _, background := range backgrounds {
			var fg, back [3]a26F4Stats
			for _, mode := range modes {
				idx := 0
				if mode == "r1" {
					idx = 1
				} else if mode == "compact" {
					idx = 2
				}
				name := fmt.Sprintf("r25_hot%d_%s_%s", percent, background, mode)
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
						t.Fatal("A2.6 F4 frozen configuration mismatch")
					}
					a25ESetup(t, ctx, p, false)
					a25ECheck(t, ctx, p, 4, 4, 20000)
					seeds := []a2Event{{1, 1, 1, 1}, {1, 1, 2, 1}, {1, 1, 3, 1}, {1, 2, 4, 1}}
					t.Logf("A26 calibration_config=%s pg=%d pool=4 slots=8 clients=32 deadline=%s rate=100 duration=30s total_capacity=20000 injection_hold=%s seed=%d policy=%s wal_timing=%s", name, version, ackBudget, a2Hold, seed, mode, walTiming)
					events, selected := a25Requests(seed, percent, "new")
					records := make([]a26R15Record, len(events))
					for i, e := range events {
						records[i].e, records[i].selected = e, selected[i]
					}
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
					origin := time.Now()
					r1 := a26R2NewGate(origin, 10000)
					go a24SamplePool(db, stop, sampleDone)
					go a26R15Observe(ctx, observer, db, origin, stop, obsDone)
					backgroundDone := make(chan []a26R15Record, 1)
					go a26R25Background(ctx, db, r1, origin, background == "mixed", mode, backgroundDone)
					for i := range events {
						scheduled := origin.Add(time.Duration(i) * 10 * time.Millisecond)
						records[i].scheduledNS = scheduled.Sub(origin).Nanoseconds()
						if wait := time.Until(scheduled); wait > 0 {
							time.Sleep(wait)
						}
						select {
						case clients <- struct{}{}:
						default:
							records[i].r.kind = "client_drop"
							records[i].outcome, records[i].stage = "NOT_COMMITTED", "client"
							records[i].entered = time.Since(origin).Nanoseconds()
							records[i].finished = records[i].entered
							continue
						}
						wg.Add(1)
						go func() {
							defer wg.Done()
							defer func() { <-clients }()
							request, cancel := context.WithTimeout(ctx, ackBudget)
							defer cancel()
							a26R25Request(request, db, gate, r1, &records[i], origin, mode, i+1)
						}()
					}
					wg.Wait()
					bg := <-backgroundDone
					close(stop)
					sampled := <-sampleDone
					observed := <-obsDone
					a25SaveObservation(t, name, observed)
					a25CState(t, gate, 0, 0)
					a26R1GateState(t, r1, 0, 0, false, false)
					if mode != "control" {
						gate = &r1.c
						a26R2TraceCheck(t, r1)
						a26R2TraceSave(t, name, r1.trace)
					}
					t.Logf("A26R25 fence_case=%s sampled_exclusive_wait=%d", name, observed.counts["app_exclusive_wait"])
					if mode != "control" && observed.counts["app_exclusive_wait"] != 0 {
						t.Error("R25 sampled candidate application exclusive waiter")
					}
					if len(clients) != 0 || gate.peak > a2HotSlots || gate.activePeak > 2 || db.Stat().AcquiredConns() != 0 || sampled.n < 2500 || sampled.peak > a2HotPool {
						t.Error("A2.6 F4 lifecycle/pool bound or release failure")
					}
					if (background == "mixed" && len(bg) != 30) || (background == "pure" && len(bg) != 0) {
						t.Error("A2.6 F4 background offer accounting")
					}
					// Preserve raw outcomes and independent fenced evidence before
					// reconciling; never change an UNKNOWN into a synthetic ACK.
					persisted, f := a26R15Save(t, ctx, db, name, "foreground", a26R25EvidenceMode(mode), records)
					seeds = append(seeds, persisted...)
					persisted, h := a26R15Save(t, ctx, db, name, "background", a26R25EvidenceMode(mode), bg)
					seeds = append(seeds, persisted...)
					fg[idx], back[idx] = f, h
					a25E2Reconcile(t, ctx, p, "shard", nil, nil, seeds)
					t.Logf("A26 calibration_summary=%s foreground=%d background=%d persisted_including_seeds=%d entry_peak=%d pool_samples=%d pool_peak=%d exact_ledger=CHECKED original_outcomes_preserved=true", name, len(records), len(bg), len(seeds), gate.peak, sampled.n, sampled.peak)
				})
			}
			for i, f := range fg {
				total[i] += f.rejected[0] + f.rejected[1]
				cold[i] += f.rejected[1]
			}
			for b := range fg[0].offered {
				c, r := fg[0], fg[2]
				if c.offered[b] != r.offered[b] || c.offered[b] == 0 || r.ack[b] == 0 || c.ack[b] == 0 {
					t.Errorf("R25 offered accounting or empty confirmed distribution hot=%d background=%s bucket=%d", percent, background, b+1)
				}
				if r.rejected[b]*100 > c.rejected[b]*100+c.offered[b] {
					t.Errorf("R25 rejection rate regression hot=%d background=%s bucket=%d control=%d compact=%d", percent, background, b+1, c.rejected[b], r.rejected[b])
				}
				if r.p99[b] > c.p99[b]+c.p99[b]/10+5*time.Millisecond {
					t.Errorf("R25 P99 regression hot=%d background=%s bucket=%d control=%s compact=%s", percent, background, b+1, c.p99[b], r.p99[b])
				}
			}
			if back[2].backgroundBad > back[0].backgroundBad {
				t.Errorf("R25 background non-waterline regression hot=%d background=%s control=%d compact=%d", percent, background, back[0].backgroundBad, back[2].backgroundBad)
			}
			t.Logf("A26R25 pair hot=%d background=%s control_reject=%v r1_reject=%v compact_reject=%v control_p99_ns=[%d %d] r1_p99_ns=[%d %d] compact_p99_ns=[%d %d] control_background_bad=%d r1_background_bad=%d compact_background_bad=%d",
				percent, background, fg[0].rejected, fg[1].rejected, fg[2].rejected, fg[0].p99[0].Nanoseconds(), fg[0].p99[1].Nanoseconds(), fg[1].p99[0].Nanoseconds(), fg[1].p99[1].Nanoseconds(), fg[2].p99[0].Nanoseconds(), fg[2].p99[1].Nanoseconds(), back[0].backgroundBad, back[1].backgroundBad, back[2].backgroundBad)
		}
	}
	t.Logf("A26R25 aggregate seed=%d control_reject=%d r1_reject=%d compact_reject=%d control_cold_reject=%d r1_cold_reject=%d compact_cold_reject=%d", seed, total[0], total[1], total[2], cold[0], cold[1], cold[2])
	if total[2] > total[0] || cold[2] > cold[0] {
		t.Error("R25 final aggregate rejection gate failed")
	}
}
