package notifications

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// Two fixed local execution slots, each claiming only when free. This is a
// test-only driver for the existing worker, not a cross-process quota.
func TestPERFF1BoundedPool(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	h := testReceiver(t, p)
	for i := 1; i <= 4; i++ {
		assertACK(t, h, 200, testOrder, fmt.Sprint(993000+i), testChildA, fmt.Sprintf("f1-pool-%d", i))
	}
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_pool_projection (resource_id text PRIMARY KEY)`)
	t.Cleanup(func() { mustExec(t, ctx, p, `DROP TABLE public.perf_f1_pool_projection`) })
	entered := make(chan Job, 4)
	release := make(chan struct{})
	workCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	prepare := func(ctx context.Context, j Job) (VerifiedResource, error) {
		entered <- j
		select {
		case <-ctx.Done():
			return VerifiedResource{}, ctx.Err()
		case <-release:
		}
		return VerifiedResource{Topic: j.Topic, ResourceID: j.ResourceID, SellerID: j.NotificationUserID,
			Apply: func(ctx context.Context, w LocalWriter) error {
				_, err := w.Exec(ctx, `INSERT INTO public.perf_f1_pool_projection VALUES($1)`, j.ResourceID)
				return err
			}}, nil
	}
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		w := NewWorker(p, testApp, map[string]Prepare{testOrder: prepare})
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 2; n++ {
				if err := w.runOnce(workCtx); err != nil {
					errs <- err
					return
				}
			}
			errs <- nil
		}()
	}
	seen := make(map[string]bool)
	for i := 0; i < 2; i++ {
		select {
		case j := <-entered:
			if seen[j.ID] || j.StoreID != testStoreA {
				t.Fatal("duplicate or foreign claim")
			}
			seen[j.ID] = true
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	assertCount(t, ctx, p, 2, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND lease_token IS NOT NULL`, testStoreA)
	assertCount(t, ctx, p, 2, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND lease_token IS NULL`, testStoreA)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_f1_pool_projection`)
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	wg.Wait()
	assertCount(t, ctx, p, 4, `SELECT count(*) FROM public.perf_f1_pool_projection`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1`, testStoreA)
	t.Log("PERF-F1 local slots=2 initial_leases=2 unclaimed=2 exact_projections=4 PASS")
}

// R07 negative control: test-only Apply shortens the existing lease inside
// the same transaction, then the DB clock passes the cutoff. The real final
// CAS must roll back both the injected change and the synthetic projection.
// This is not a natural 45s lease expiration or COMMIT network fault.
func TestPERFF1FinalLeaseFence(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	assertACK(t, testReceiver(t, p), 200, testOrder, "993101", testChildA, "f1-final-fence")
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_fence_projection (resource_id text PRIMARY KEY)`)
	t.Cleanup(func() { mustExec(t, ctx, p, `DROP TABLE public.perf_f1_fence_projection`) })
	w := NewWorker(p, testApp, map[string]Prepare{testOrder: func(context.Context, Job) (VerifiedResource, error) {
		return VerifiedResource{}, errors.New("unexpected prepare")
	}})
	j, err := w.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	applied := false
	r := VerifiedResource{Topic: j.Topic, ResourceID: j.ResourceID, SellerID: j.NotificationUserID,
		Apply: func(ctx context.Context, tx LocalWriter) error {
			applied = true
			if _, err := tx.Exec(ctx, `INSERT INTO public.perf_f1_fence_projection VALUES($1)`, j.ResourceID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE app.meli_notification_jobs SET lease_until=clock_timestamp()+interval '50 milliseconds' WHERE id=$1`, j.ID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `SELECT pg_sleep(0.1)`)
			return err
		}}
	if err := w.finish(ctx, j, r); !errors.Is(err, errLeaseLost) || !applied {
		t.Fatalf("final fence applied=%t err=%v", applied, err)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_f1_fence_projection`)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1 AND lease_token=$2 AND generation=$3`, j.ID, j.leaseToken, j.generation)
	// The initial lease mutation was rolled back. Explicitly expire the lease
	// to exercise replacement and prove the old token cannot reach Apply.
	mustExec(t, ctx, p, `UPDATE app.meli_notification_jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, j.ID)
	next, err := w.claim(ctx)
	if err != nil || next.ID != j.ID || next.leaseToken == j.leaseToken {
		t.Fatalf("replacement identity/token invalid: %v", err)
	}
	applied = false
	if err := w.finish(ctx, j, r); !errors.Is(err, errLeaseLost) || applied {
		t.Fatalf("stale token applied=%t err=%v", applied, err)
	}
	r.Apply = func(ctx context.Context, tx LocalWriter) error {
		_, err := tx.Exec(ctx, `INSERT INTO public.perf_f1_fence_projection VALUES($1)`, next.ResourceID)
		return err
	}
	if err := w.finish(ctx, next, r); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_f1_fence_projection`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1`, j.ID)
	t.Log("PERF-F1 R07 before-final-CAS injected expiry rollback and replacement fence PASS")
}
