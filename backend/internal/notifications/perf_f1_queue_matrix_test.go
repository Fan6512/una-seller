package notifications

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// Local queue/finish capacity only: no external requests, production pool
// changes, durable global slots, or pacing changes. Each round uses the
// existing isolated database guard and real claim/finish path.
func TestPERFF1QueueConcurrencyMatrix(t *testing.T) {
	const jobs = 64
	for _, slots := range []int{1, 2, 4, 8, 16, 32} {
		t.Run(fmt.Sprintf("slots_%d", slots), func(t *testing.T) {
			ctx, p := testDatabase(t)
			seedStores(t, ctx, p)
			defer cleanStores(t, ctx, p)
			mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_matrix_projection (resource_id text PRIMARY KEY)`)
			t.Cleanup(func() {
				mustExec(t, ctx, p, `DROP TABLE public.perf_f1_matrix_projection`)
			})
			h := testReceiver(t, p)
			for i := 0; i < jobs; i++ {
				assertACK(t, h, 200, testOrder, fmt.Sprint(995000+i), testChildA, fmt.Sprintf("f1-matrix-%d-%d", slots, i))
			}
			prepare := func(ctx context.Context, j Job) (VerifiedResource, error) {
				return VerifiedResource{Topic: j.Topic, ResourceID: j.ResourceID, SellerID: j.NotificationUserID,
					Apply: func(ctx context.Context, tx LocalWriter) error {
						_, err := tx.Exec(ctx, `INSERT INTO public.perf_f1_matrix_projection VALUES($1)`, j.ResourceID)
						return err
					}}, nil
			}
			durations := make([]time.Duration, jobs)
			errs := make(chan error, slots)
			startGate := make(chan struct{})
			var wg sync.WaitGroup
			for slot := 0; slot < slots; slot++ {
				wg.Add(1)
				go func(slot int) {
					defer wg.Done()
					w := NewWorker(p, testApp, map[string]Prepare{testOrder: prepare})
					<-startGate
					for i := slot; i < jobs; i += slots {
						start := time.Now()
						if err := w.runOnce(ctx); err != nil {
							errs <- err
							return
						}
						durations[i] = time.Since(start)
					}
				}(slot)
			}
			start := time.Now()
			close(startGate)
			wg.Wait()
			elapsed := time.Since(start)
			close(errs)
			for err := range errs {
				t.Fatal(err)
			}
			assertCount(t, ctx, p, jobs, `SELECT count(*) FROM public.perf_f1_matrix_projection`)
			assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1`, testStoreA)
			slices.Sort(durations)
			t.Logf("PERF-F1 queue_matrix slots=%d jobs=%d pool_max=%d elapsed=%s completion_per_s=%.2f dispatch_p50=%s dispatch_p95=%s external_gets=0",
				slots, jobs, p.DB.Config().MaxConns, elapsed, float64(jobs)/elapsed.Seconds(), durations[(jobs*50+99)/100-1], durations[(jobs*95+99)/100-1])
		})
	}
}
