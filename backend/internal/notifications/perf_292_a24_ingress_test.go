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
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var errA24IngressFull = errors.New("A2.4 synthetic ingress full")

// The same eight ingress positions cover queued and executing requests.
// A hard floor is never borrowed at ingress; idle DB permits are borrowed
// by the existing fair pool gate. No preemption, extra queue or DB pool.
type a24Ingress struct {
	mu      sync.Mutex
	reserve int
	used    [2]int
	peak    [2]int
	total   int
}

func (g *a24Ingress) try(ctx context.Context, bucket int) (func(), error) {
	b := bucket - 1
	if b < 0 || b > 1 || g.reserve < 0 || g.reserve > a2HotSlots/2 {
		return nil, errors.New("A2.4 invalid synthetic ingress configuration")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g.used[0]+g.used[1] >= a2HotSlots || g.used[b] >= a2HotSlots-g.reserve {
		return nil, errA24IngressFull
	}
	g.used[b]++
	g.peak[b] = max(g.peak[b], g.used[b])
	g.total = max(g.total, g.used[0]+g.used[1])
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.used[b]--
		})
	}, nil
}

func TestPERFB1A292A24IngressContracts(t *testing.T) {
	for _, reserve := range []int{0, 1, 2} {
		for first := 1; first <= 2; first++ {
			g := &a24Ingress{reserve: reserve}
			ctx := context.Background()
			var releases []func()
			for i := 0; i < a2HotSlots-reserve; i++ {
				release, err := g.try(ctx, first)
				if err != nil {
					t.Fatal(err)
				}
				releases = append(releases, release)
			}
			if _, err := g.try(ctx, first); !errors.Is(err, errA24IngressFull) {
				t.Fatalf("A2.4 same-domain floor violated reserve=%d first=%d err=%v", reserve, first, err)
			}
			for i := 0; i < reserve; i++ {
				release, err := g.try(ctx, 3-first)
				if err != nil {
					t.Fatal(err)
				}
				releases = append(releases, release)
			}
			if _, err := g.try(ctx, 3-first); !errors.Is(err, errA24IngressFull) {
				t.Fatalf("A2.4 total ingress limit violated: %v", err)
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := g.try(cancelled, first); !errors.Is(err, context.Canceled) {
				t.Fatalf("A2.4 cancelled request acquired entry: %v", err)
			}
			for _, release := range releases {
				release()
				release()
			}
			if g.used != [2]int{} || g.total != a2HotSlots {
				t.Fatalf("A2.4 ingress accounting failed: used=%v peak=%d", g.used, g.total)
			}
		}
		// Simultaneous offers must also preserve the total and both floors.
		g := &a24Ingress{reserve: reserve}
		unblock := make(chan struct{})
		var offered, drained sync.WaitGroup
		offered.Add(64)
		drained.Add(64)
		for i := 0; i < 64; i++ {
			go func() {
				defer drained.Done()
				release, err := g.try(context.Background(), i%2+1)
				offered.Done()
				if err == nil {
					<-unblock
					release()
				} else if !errors.Is(err, errA24IngressFull) {
					t.Errorf("A2.4 unexpected ingress error: %v", err)
				}
			}()
		}
		offered.Wait()
		g.mu.Lock()
		used := g.used
		g.mu.Unlock()
		close(unblock)
		drained.Wait()
		if used[0]+used[1] != a2HotSlots || used[0] > a2HotSlots-reserve || used[1] > a2HotSlots-reserve || g.used != [2]int{} {
			t.Fatalf("A2.4 concurrent bounds failed reserve=%d used=%v final=%v", reserve, used, g.used)
		}
	}
	// Borrow all four DB permits when the other domain is idle; once both
	// domains wait, cold receives the next released permit, not a fifth.
	g := &a2FairGate{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var holders []func()
	for i := 0; i < a2HotPool; i++ {
		release, err := g.acquire(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		holders = append(holders, release)
	}
	type outcome struct {
		release func()
		err     error
	}
	start := func(ctx context.Context, bucket int) <-chan outcome {
		ch := make(chan outcome, 1)
		go func() {
			release, err := g.acquire(ctx, bucket)
			ch <- outcome{release, err}
		}()
		return ch
	}
	waitQueues := func(hot, cold int) {
		t.Helper()
		for {
			g.mu.Lock()
			ok := len(g.queues[0]) == hot && len(g.queues[1]) == cold
			g.mu.Unlock()
			if ok {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("A2.4 expected pool queue state not observed")
			case <-time.After(time.Millisecond):
			}
		}
	}
	get := func(ch <-chan outcome) outcome {
		t.Helper()
		select {
		case r := <-ch:
			return r
		case <-ctx.Done():
			t.Fatal("A2.4 missing pool permit result")
			return outcome{}
		}
	}
	abortedCtx, abort := context.WithCancel(ctx)
	defer abort()
	aborted := start(abortedCtx, 1)
	waitQueues(1, 0)
	hot := start(ctx, 1)
	cold := start(ctx, 2)
	waitQueues(2, 1)
	abort()
	if r := get(aborted); !errors.Is(r.err, context.Canceled) || r.release != nil {
		t.Fatalf("A2.4 canceled waiter received a permit: %v", r.err)
	}
	waitQueues(1, 1)
	holders[0]()
	c := get(cold)
	if c.err != nil || c.release == nil {
		t.Fatalf("A2.4 cold next-turn grant missing: %v", c.err)
	}
	select {
	case h := <-hot:
		if h.release != nil {
			h.release()
		}
		t.Fatal("A2.4 hot overtook queued cold or pool overcommitted")
	default:
	}
	c.release()
	h := get(hot)
	if h.err != nil || h.release == nil {
		t.Fatalf("A2.4 hot follow-up grant missing: %v", h.err)
	}
	h.release()
	for _, release := range holders[1:] {
		release()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.inUse != 0 || len(g.queues[0])+len(g.queues[1]) != 0 {
		t.Fatal("A2.4 pool permit or waiter leak")
	}
	t.Log("A24 contracts ingress_bounds=PASS symmetric_floor=PASS cancellation=PASS idempotent_release=PASS pool_borrow=PASS next_turn=PASS permit_release=PASS")
}

type a24PoolSamples struct {
	n, sum, peak int
}

func a24SamplePool(db *pgxpool.Pool, stop <-chan struct{}, done chan<- a24PoolSamples) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var s a24PoolSamples
	for {
		select {
		case <-stop:
			done <- s
			return
		case <-ticker.C:
			n := int(db.Stat().AcquiredConns())
			s.n++
			s.sum += n
			s.peak = max(s.peak, n)
		}
	}
}

// Integer nanoseconds, sorted nearest-rank. Raw rows are preserved in a
// separate artifact; never infer a percentile from formatted mixed units.
func a24Latency(t *testing.T, values []int64) string {
	t.Helper()
	if len(values) == 0 {
		return "n=0"
	}
	slices.Sort(values)
	at := func(p int) int64 { return values[(len(values)*p+99)/100-1] }
	p50, p95, p99, maximum := at(50), at(95), at(99), values[len(values)-1]
	if p50 < 0 || p50 > p95 || p95 > p99 || p99 > maximum {
		t.Fatal("A2.4 non-monotone latency evidence")
	}
	return fmt.Sprintf("n=%d p50_ns=%d p95_ns=%d p99_ns=%d max_ns=%d", len(values), p50, p95, p99, maximum)
}

func a24Report(t *testing.T, name string, events []a2Event, results []a2HotResult, slow []bool, lag []time.Duration, admitted []bool, entry []time.Duration) {
	t.Helper()
	var raw bytes.Buffer
	raw.WriteString("index,bucket,result,admitted,elapsed_ns,pool_gate_ns,entry_ns,launch_lag_ns,injection_selected,injected,idle_reject,over_budget\n")
	for i, r := range results {
		fmt.Fprintf(&raw, "%d,%d,%s,%t,%d,%d,%d,%d,%t,%t,%t,%t\n", i, events[i].bucket, r.kind, admitted[i], r.elapsed.Nanoseconds(), r.queue.Nanoseconds(), entry[i].Nanoseconds(), lag[i].Nanoseconds(), slow[i], r.injected, r.idleRejected, r.overBudget)
	}
	data := raw.Bytes()
	dir := os.Getenv("A24_RAW_DIR")
	if dir == "" {
		t.Fatal("A2.4 raw evidence destination missing")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A24 raw_case=%s rows=%d sha256=%x", name, len(results), sha256.Sum256(data))
	for b := 1; b <= 2; b++ {
		counts := make(map[string]int)
		var offered, selected, injected, idleReject, overBudget, ackOverBudget int
		var ack, wait, launchLag []int64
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
			}
			launchLag = append(launchLag, lag[i].Nanoseconds())
		}
		t.Logf("A24 hot_case=%s bucket=%d offered=%d ack=%d slot=%d gate=%d deadline=%d capacity=%d unknown=%d client_drop=%d error=%d idle_reject=%d injection_offered=%d injected=%d over_budget=%d ack_over_budget=%d ack_latency=(%s) gate_wait=(%s) launch_lag=(%s)",
			name, b, offered, counts["ack"], counts["slot"], counts["gate"], counts["deadline"], counts["capacity"], counts["unknown"], counts["client_drop"], counts["error"], idleReject, selected, injected, overBudget, ackOverBudget, a24Latency(t, ack), a24Latency(t, wait), a24Latency(t, launchLag))
		if counts["ack"]+counts["slot"]+counts["gate"]+counts["deadline"]+counts["capacity"]+counts["unknown"]+counts["client_drop"]+counts["error"] != offered ||
			counts["unknown"] != 0 || counts["client_drop"] != 0 || counts["error"] != 0 || counts["capacity"] != 0 || ackOverBudget != 0 {
			t.Error("A2.4 safety/accounting failed; retain raw round")
		}
	}
}

func TestPERFB1A292A24IngressHotFairness(t *testing.T) {
	if os.Getenv("WH_PERF_292_A24") != "1" {
		t.Skip("explicit isolated #292-A2.4 cohort required")
	}
	perfRequireIsolation(t)
	for _, percent := range []int{80, 95} {
		for _, kind := range []string{"merge", "new"} {
			for _, reserve := range []int{0, 1, 2} {
				name := fmt.Sprintf("hot%d_%s_reserve%d", percent, kind, reserve)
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
						t.Fatal("A2.4 frozen configuration mismatch")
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
					t.Logf("A24 hot_config=%s pg=%d pool=4 slots=8 clients=32 budget=%s rate=100 duration=30s total_capacity=20000 injection_hold=%s floor=%d", name, version, ackBudget, a2Hold, reserve)
					events, slow := a2HotRequests(percent, kind == "new")
					results := make([]a2HotResult, len(events))
					lag, entry := make([]time.Duration, len(events)), make([]time.Duration, len(events))
					admitted := make([]bool, len(events))
					ingress, fair := &a24Ingress{reserve: reserve}, &a2FairGate{}
					clients := make(chan struct{}, a2HotClients)
					var wg sync.WaitGroup
					stop, sampleDone := make(chan struct{}), make(chan a24PoolSamples, 1)
					go a24SamplePool(db, stop, sampleDone)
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
								results[i] = a2HotResult{kind: reason, elapsed: time.Since(begin), idleRejected: db.Stat().AcquiredConns() < a2HotPool}
								return
							}
							admitted[i] = true
							r := a2HotDo(requestCtx, db, nil, fair, "fair", e, slow[i])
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
					after := db.Stat()
					if len(clients) != 0 || ingress.used != [2]int{} || ingress.total > a2HotSlots ||
						ingress.peak[0] > a2HotSlots-reserve || ingress.peak[1] > a2HotSlots-reserve ||
						fair.inUse != 0 || len(fair.queues[0])+len(fair.queues[1]) != 0 || after.AcquiredConns() != 0 ||
						sampled.n < 2500 || sampled.peak > a2HotPool {
						t.Error("A2.4 ingress/pool bound, sampling or release failure")
					}
					a24Report(t, name, events, results, slow, lag, admitted, entry)
					a2HotReconcile(t, ctx, p, events, results, seeds)
					var hotUsed, coldUsed int
					if err := db.QueryRow(ctx, "SELECT max(receipts) FILTER (WHERE bucket=1),max(receipts) FILTER (WHERE bucket=2) FROM public.perf_a2_budget").Scan(&hotUsed, &coldUsed); err != nil {
						t.Fatal(err)
					}
					t.Logf("A24 hot_summary=%s launch=%s drain=%s entry_peak=%d hot_peak=%d cold_peak=%d pool_samples=%d pool_sum=%d pool_peak=%d fair_queue_peak=%d pool_acquire_delta=%s empty_delta=%d hot_receipts=%d cold_receipts=%d allocated_each=10000 exact_receipt_job_app_ledger=CHECKED permit_release=CHECKED",
						name, launch, drain, ingress.total, ingress.peak[0], ingress.peak[1], sampled.n, sampled.sum, sampled.peak, fair.peak, after.AcquireDuration()-before.AcquireDuration(), after.EmptyAcquireCount()-before.EmptyAcquireCount(), hotUsed, coldUsed)
				})
			}
		}
	}
}
