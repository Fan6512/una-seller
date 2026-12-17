package notifications

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type perfF1MatrixRound struct {
	elapsed              time.Duration
	dispatch, endToEnd   []time.Duration
	acquires, waits      int64
	acquireTime          time.Duration
	sampledPeak, poolMax int32
}

func perfF1Percentile(values []time.Duration, pct int) time.Duration {
	slices.Sort(values)
	return values[(len(values)*pct+99)/100-1]
}

// Reproducible shuffled order, three rounds per slot count, prewarmed pool
// and real queue/runOnce with synthetic Apply. Pool peak is sampled, not
// a configured cap. This does not measure external GET or production pacing.
func TestPERFF1QueueConcurrencyMatrix(t *testing.T) {
	const jobs, rounds = 64, 3
	slotCounts := []int{1, 2, 4, 8, 16, 32}
	results := make(map[int][]perfF1MatrixRound)
	rng := rand.New(rand.NewSource(288))
	for round := 1; round <= rounds; round++ {
		order := slices.Clone(slotCounts)
		rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		t.Logf("PERF-F1 round=%d seeded_order=%v", round, order)
		for _, slots := range order {
			t.Run(fmt.Sprintf("round_%d_slots_%d", round, slots), func(t *testing.T) {
				results[slots] = append(results[slots], perfF1MeasureQueueRound(t, slots, jobs))
			})
		}
	}
	for _, slots := range slotCounts {
		t.Run(fmt.Sprintf("slots_%d", slots), func(t *testing.T) {
			got := results[slots]
			if len(got) != rounds {
				t.Fatalf("completed rounds=%d want=%d", len(got), rounds)
			}
			var elapsed, acquireTime time.Duration
			var dispatch, endToEnd []time.Duration
			var acquires, waits int64
			var peak int32
			for _, r := range got {
				elapsed += r.elapsed
				acquireTime += r.acquireTime
				acquires += r.acquires
				waits += r.waits
				peak = max(peak, r.sampledPeak)
				dispatch = append(dispatch, r.dispatch...)
				endToEnd = append(endToEnd, r.endToEnd...)
			}
			t.Logf("PERF-F1 queue_matrix slots=%d jobs=%d pool_max=%d rounds=%d total_jobs=%d elapsed=%s completion_per_s=%.2f dispatch_p50=%s dispatch_p95=%s end_to_end_p50=%s end_to_end_p95=%s pool_sampled_peak=%d pool_acquires=%d pool_empty_acquires=%d pool_acquire_time=%s external_gets=0",
				slots, jobs, got[0].poolMax, rounds, len(dispatch), elapsed, float64(len(dispatch))/elapsed.Seconds(),
				perfF1Percentile(dispatch, 50), perfF1Percentile(dispatch, 95), perfF1Percentile(endToEnd, 50), perfF1Percentile(endToEnd, 95), peak, acquires, waits, acquireTime)
		})
	}
}

func perfF1MeasureQueueRound(t *testing.T, slots, jobs int) perfF1MatrixRound {
	t.Helper()
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_matrix_projection (resource_id text PRIMARY KEY)`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP TABLE public.perf_f1_matrix_projection`)
	})
	h := testReceiver(t, p)
	batch := func(n, base int) (result perfF1MatrixRound) {
		enqueued := make(map[string]time.Time, n)
		want := make([]string, 0, n)
		for i := 0; i < n; i++ {
			id := fmt.Sprint(base + i)
			want = append(want, id)
			enqueued[id] = time.Now()
			assertACK(t, h, 200, testOrder, id, testChildA, "f1-matrix-"+id)
		}
		result.dispatch = make([]time.Duration, n)
		result.endToEnd = make([]time.Duration, n)
		errs := make(chan error, slots)
		startGate := make(chan struct{})
		var wg sync.WaitGroup
		var prepared, applied atomic.Int64
		before := p.DB.Stat()
		for slot := 0; slot < slots; slot++ {
			wg.Add(1)
			go func(slot int) {
				defer wg.Done()
				var resource string
				prepare := func(ctx context.Context, j Job) (VerifiedResource, error) {
					if resource != "" || j.Attempt() != 1 || j.StoreID != testStoreA || j.Topic != testOrder {
						return VerifiedResource{}, fmt.Errorf("unexpected claim or retry")
					}
					if _, ok := enqueued[j.ResourceID]; !ok {
						return VerifiedResource{}, fmt.Errorf("foreign resource")
					}
					resource = j.ResourceID
					prepared.Add(1)
					return VerifiedResource{Topic: j.Topic, ResourceID: j.ResourceID, SellerID: j.NotificationUserID,
						Apply: func(ctx context.Context, tx LocalWriter) error {
							_, err := tx.Exec(ctx, `INSERT INTO public.perf_f1_matrix_projection VALUES($1)`, j.ResourceID)
							if err == nil {
								applied.Add(1)
							}
							return err
						}}, nil
				}
				w := NewWorker(p, testApp, map[string]Prepare{testOrder: prepare})
				<-startGate
				for i := slot; i < n; i += slots {
					resource = ""
					start := time.Now()
					if err := w.runOnce(ctx); err != nil {
						errs <- err
						return
					}
					if resource == "" {
						errs <- fmt.Errorf("dispatch returned without a prepared job")
						return
					}
					result.dispatch[i] = time.Since(start)
					result.endToEnd[i] = time.Since(enqueued[resource])
				}
			}(slot)
		}
		stopSample := make(chan struct{})
		peakCh := make(chan int32, 1)
		go func() {
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
			peak := p.DB.Stat().AcquiredConns()
			for {
				select {
				case <-ticker.C:
					peak = max(peak, p.DB.Stat().AcquiredConns())
				case <-stopSample:
					peakCh <- max(peak, p.DB.Stat().AcquiredConns())
					return
				}
			}
		}()
		start := time.Now()
		close(startGate)
		wg.Wait()
		result.elapsed = time.Since(start)
		close(stopSample)
		result.sampledPeak = <-peakCh
		after := p.DB.Stat()
		result.poolMax = after.MaxConns()
		result.acquires = after.AcquireCount() - before.AcquireCount()
		result.waits = after.EmptyAcquireCount() - before.EmptyAcquireCount()
		result.acquireTime = after.AcquireDuration() - before.AcquireDuration()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		if prepared.Load() != int64(n) || applied.Load() != int64(n) {
			t.Fatalf("prepared=%d applied=%d want=%d", prepared.Load(), applied.Load(), n)
		}
		rows, err := p.DB.Query(ctx, `SELECT resource_id FROM public.perf_f1_matrix_projection ORDER BY resource_id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var actual []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			actual = append(actual, id)
		}
		if err := rows.Err(); err != nil || !slices.Equal(actual, want) {
			t.Fatalf("projection mismatch: got=%v want=%v err=%v", actual, want, err)
		}
		assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1`, testStoreA)
		return result
	}
	// Warm every configured pool connection without increasing capacity.
	var releases []func()
	for i := int32(0); i < p.DB.Config().MaxConns; i++ {
		conn, err := p.DB.Acquire(ctx)
		if err != nil {
			for _, release := range releases {
				release()
			}
			t.Fatal(err)
		}
		releases = append(releases, conn.Release)
	}
	for _, release := range releases {
		release()
	}
	batch(8, 996000)
	mustExec(t, ctx, p, `DELETE FROM public.perf_f1_matrix_projection`)
	r := batch(jobs, 995000)
	t.Logf("PERF-F1 matrix_round slots=%d prepared=%d applied=%d first_attempt_only=true exact_projection=true queue_empty=true elapsed=%s completion_per_s=%.2f dispatch_p95=%s end_to_end_p95=%s pool_sampled_peak=%d pool_empty_acquires=%d pool_acquire_time=%s",
		slots, jobs, jobs, r.elapsed, float64(jobs)/r.elapsed.Seconds(), perfF1Percentile(r.dispatch, 95), perfF1Percentile(r.endToEnd, 95), r.sampledPeak, r.waits, r.acquireTime)
	return r
}
