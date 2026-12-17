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

func a26Observe(ctx context.Context, conn *pgx.Conn, db *pgxpool.Pool, origin time.Time, stop <-chan struct{}, done chan<- a25Observation) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	o := a25Observation{counts: make(map[string]int)}
	o.raw.WriteString("sample,elapsed_ns,acquired,pid,wait_type,wait_event,blockers,class\n")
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
			at := time.Since(origin).Nanoseconds()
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

// New, fixed calibration seeds. No budget policy is applied to this load.
// The observer and all request records use the same monotonic origin.
func TestPERFB1A292A26Calibration(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26B2A") != "1" {
		t.Skip("explicit isolated A2.6-B2a calibration required")
	}
	perfRequireIsolation(t)
	seed, err := strconv.ParseInt(os.Getenv("A25_SEED"), 10, 64)
	if err != nil || (seed != 29261 && seed != 29262) {
		t.Fatal("A2.6 calibration seed not pre-registered")
	}
	percents := []int{80, 95}
	backgrounds := []string{"pure", "mixed"}
	if seed == 29262 {
		slices.Reverse(percents)
		slices.Reverse(backgrounds)
	}
	for _, percent := range percents {
		for _, background := range backgrounds {
			name := fmt.Sprintf("cal_hot%d_%s", percent, background)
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
					t.Fatal("A2.6 calibration frozen configuration mismatch")
				}
				a25ESetup(t, ctx, p, false)
				a25ECheck(t, ctx, p, 4, 4, 20000)
				seeds := []a2Event{{1, 1, 1, 1}, {1, 1, 2, 1}, {1, 1, 3, 1}, {1, 2, 4, 1}}
				t.Logf("A26 calibration_config=%s pg=%d pool=4 slots=8 clients=32 deadline=%s rate=100 duration=30s total_capacity=20000 injection_hold=%s seed=%d policy=none wal_timing=%s", name, version, ackBudget, a2Hold, seed, walTiming)
				events, selected := a25Requests(seed, percent, "new")
				records := make([]a26Calibration, len(events))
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
				go a24SamplePool(db, stop, sampleDone)
				go a26Observe(ctx, observer, db, origin, stop, obsDone)
				backgroundDone := make(chan []a26Calibration, 1)
				go a26CalibrationBackground(ctx, db, origin, background == "mixed", backgroundDone)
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
						a26CalibrationRequest(request, db, gate, &records[i], origin)
					}()
				}
				wg.Wait()
				bg := <-backgroundDone
				close(stop)
				sampled := <-sampleDone
				observed := <-obsDone
				a25SaveObservation(t, name, observed)
				a25CState(t, gate, 0, 0)
				if len(clients) != 0 || gate.peak > a2HotSlots || gate.activePeak > 2 || db.Stat().AcquiredConns() != 0 || sampled.n < 2500 || sampled.peak > a2HotPool {
					t.Error("A2.6 calibration lifecycle/pool bound or release failure")
				}
				if (background == "mixed" && len(bg) != 30) || (background == "pure" && len(bg) != 0) {
					t.Error("A2.6 calibration background offer accounting")
				}
				// Preserve raw outcomes and independent fenced evidence before
				// reconciling; never change an UNKNOWN into a synthetic ACK.
				seeds = append(seeds, a26CalibrationSave(t, ctx, db, name, "foreground", records)...)
				seeds = append(seeds, a26CalibrationSave(t, ctx, db, name, "background", bg)...)
				a25E2Reconcile(t, ctx, p, "shard", nil, nil, seeds)
				t.Logf("A26 calibration_summary=%s foreground=%d background=%d persisted_including_seeds=%d entry_peak=%d pool_samples=%d pool_peak=%d exact_ledger=CHECKED original_outcomes_preserved=true", name, len(records), len(bg), len(seeds), gate.peak, sampled.n, sampled.peak)
			})
		}
	}
}
