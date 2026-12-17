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

// Capture actual outer transaction timing without altering the D1 protocol.
// Acquire/Begin/prepare/COMMIT are shared batch phases, not additive
// per-member costs. Nested SAVEPOINT releases are not counted as COMMIT.
type a25D2Timing struct {
	db      *pgxpool.Pool
	conn    *pgxpool.Conn
	acquire time.Duration
	begin   time.Duration
	ready   time.Time
	commit  time.Duration
}

type a25D2Tx struct {
	pgx.Tx
	timing *a25D2Timing
}

func (t *a25D2Tx) Commit(ctx context.Context) error {
	start := time.Now()
	err := t.Tx.Commit(ctx)
	t.timing.commit = time.Since(start)
	return err
}

func (t *a25D2Timing) Begin(ctx context.Context) (pgx.Tx, error) {
	start := time.Now()
	conn, err := t.db.Acquire(ctx)
	t.acquire = time.Since(start)
	if err != nil {
		return nil, err
	}
	t.conn = conn
	start = time.Now()
	tx, err := conn.Begin(ctx)
	t.begin = time.Since(start)
	if err != nil {
		return nil, err
	}
	t.ready = time.Now()
	return &a25D2Tx{Tx: tx, timing: t}, nil
}

func a25D2RunBatch(ctx context.Context, db *pgxpool.Pool, batch []*a25D2Ticket) ([]a25Result, a25DOutcome) {
	members := make([]a25DMember, len(batch))
	results := make([]a25Result, len(batch))
	for i, w := range batch {
		members[i] = w.member
	}
	timing := &a25D2Timing{db: db}
	var prepare time.Duration
	out := a25DBatch(ctx, timing, members, func(batchCtx context.Context) {
		prepare = time.Since(timing.ready)
		// Preserve the per-selected-member injected delay. Never replace
		// multiple selected members with one 80ms sleep.
		for i, w := range batch {
			if !w.slow || batchCtx.Err() != nil {
				continue
			}
			results[i].injected = true
			start := time.Now()
			timer := time.NewTimer(a2Hold)
			select {
			case <-timer.C:
			case <-batchCtx.Done():
			}
			timer.Stop()
			results[i].hold = time.Since(start)
		}
	})
	if timing.conn != nil {
		timing.conn.Release()
	}
	for i := range results {
		results[i].kind = out.kinds[i]
		results[i].acquire = timing.acquire
		results[i].begin = timing.begin
		results[i].prepare = prepare
		results[i].commit = timing.commit
	}
	return results, out
}

func a25D2SaveBatches(t *testing.T, name string, stats []a25D2Stat, links []a25D2Result, results []a25Result, limit int) {
	t.Helper()
	var raw bytes.Buffer
	raw.WriteString("record,batch_id,bucket,size,attempted,confirmed,elapsed_ns,request_index,result\n")
	var histogram [5]int
	attempts, confirmed, members := 0, 0, 0
	byID := make(map[int]a25D2Stat, len(stats))
	actual := make(map[int]int)
	for _, s := range stats {
		if s.size < 1 || s.size > limit || s.id != len(byID)+1 || (s.confirmed && !s.attempted) {
			t.Fatal("A2.5-D2 invalid batch record")
		}
		byID[s.id] = s
		histogram[s.size]++
		members += s.size
		if s.attempted {
			attempts++
		}
		if s.confirmed {
			confirmed++
		}
		fmt.Fprintf(&raw, "batch,%d,%d,%d,%t,%t,%d,,\n", s.id, s.bucket, s.size, s.attempted, s.confirmed, s.elapsed.Nanoseconds())
	}
	for i, link := range links {
		s, ok := byID[link.batch]
		if link.batch != 0 {
			if !ok || link.size != s.size {
				t.Fatal("A2.5-D2 unknown batch/member link")
			}
			actual[link.batch]++
		} else if results[i].kind == "ack" {
			t.Fatal("A2.5-D2 ACK without batch")
		}
		if results[i].kind == "ack" && !s.confirmed {
			t.Fatal("A2.5-D2 ACK without confirmed COMMIT")
		}
		fmt.Fprintf(&raw, "member,%d,,%d,,,,%d,%s\n", link.batch, link.size, i, results[i].kind)
	}
	for id, s := range byID {
		if actual[id] != s.size {
			t.Fatal("A2.5-D2 batch/member count mismatch")
		}
	}
	data := raw.Bytes()
	dir := os.Getenv("A25_RAW_DIR")
	if dir == "" {
		t.Fatal("A2.5-D2 raw directory missing")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+"-batches.csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A25D2 batch_case=%s limit=%d batches=%d members=%d commit_attempts=%d confirmed_commits=%d size1=%d size2=%d size3=%d size4=%d sha256=%x", name, limit, len(stats), members, attempts, confirmed, histogram[1], histogram[2], histogram[3], histogram[4], sha256.Sum256(data))
}

func TestPERFB1A292A25D2Hot(t *testing.T) {
	if os.Getenv("WH_PERF_292_A25D2") != "1" {
		t.Skip("explicit isolated #292-A2.5-D2 cohort required")
	}
	perfRequireIsolation(t)
	seed, err := strconv.ParseInt(os.Getenv("A25_SEED"), 10, 64)
	if err != nil || (seed != 29251 && seed != 29252) {
		t.Fatal("A2.5-D2 seed not pre-registered")
	}
	limits := []int{1, 2, 4}
	if seed == 29252 {
		slices.Reverse(limits)
	}
	for _, percent := range []int{80, 95} {
		for _, limit := range limits {
			name := fmt.Sprintf("hot%d_new_batch%d", percent, limit)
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
					t.Fatal("A2.5-D2 frozen configuration mismatch")
				}
				a2HotSetup(t, ctx, p)
				seeds := []a2Event{{1, 1, 1, 1}, {1, 1, 2, 1}, {1, 1, 3, 1}, {1, 2, 4, 1}}
				a2HotCheck(t, ctx, p, len(seeds))
				t.Logf("A25 hot_config=%s pg=%d pool=4 slots=8 clients=32 budget=%s rate=100 duration=30s total_capacity=20000 injection_hold=%s seed=%d wal_timing=%s", name, version, ackBudget, a2Hold, seed, walTiming)
				events, slow := a25Requests(seed, percent, "new")
				results := make([]a25Result, len(events))
				lag, entry := make([]time.Duration, len(events)), make([]time.Duration, len(events))
				admitted := make([]bool, len(events))
				links := make([]a25D2Result, len(events))
				gate := &a25D2Gate{limit: limit, execute: func(batch []*a25D2Ticket) ([]a25Result, a25DOutcome) {
					return a25D2RunBatch(ctx, db, batch)
				}}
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
						w := &a25D2Ticket{member: a25DMember{requestCtx, e}, index: i, slow: slow[i], done: make(chan a25D2Result, 1)}
						err := gate.join(w)
						entry[i] = time.Since(begin)
						var r a25Result
						if err != nil {
							switch {
							case errors.Is(err, errA24IngressFull):
								r.kind = "slot"
							case requestCtx.Err() != nil:
								r.kind = "deadline"
							default:
								r.kind = "error"
							}
							r.idleRejected = db.Stat().AcquiredConns() < a2HotPool
						} else {
							admitted[i] = true
							links[i] = gate.wait(w)
							r = links[i].result
						}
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
				a25D2Check(t, gate, 0, 0)
				if len(clients) != 0 || after.AcquiredConns() != 0 || sampled.n < 2500 || sampled.peak > a2HotPool {
					t.Error("A2.5-D2 lifecycle/pool bound, sampling or release failure")
				}
				a25D2SaveBatches(t, name, gate.stats, links, results, limit)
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
				t.Logf("A25 hot_summary=%s launch=%s drain=%s entry_peak=%d pool_samples=%d pool_sum=%d pool_peak=%d domain_wait_peak=%d pool_acquire_delta=%s empty_delta=%d hot_receipts=%d cold_receipts=%d allocated_each=10000 exact_receipt_job_app_ledger=CHECKED permit_release=CHECKED",
					name, launch, drain, gate.peak, sampled.n, sampled.sum, sampled.peak, gate.waitMax, after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount(), hotUsed, coldUsed)
			})
		}
	}
}
