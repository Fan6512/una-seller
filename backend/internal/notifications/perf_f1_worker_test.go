package notifications

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// First isolated F1 slice: exercise existing claim/finish with two consumers.
// No changes to Worker.Run, coordinator, activation or production scheduling.
func TestPERFF1ConcurrentClaims(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	h := testReceiver(t, p)
	assertACK(t, h, 200, testOrder, "991001", testChildA, "f1-a")
	assertACK(t, h, 200, testOrder, "991002", testChildB, "f1-b")
	first := NewWorker(p, testApp, map[string]Prepare{testOrder: func(context.Context, Job) (VerifiedResource, error) {
		return VerifiedResource{}, errors.New("unexpected prepare")
	}})
	second := NewWorker(p, testApp, first.handlers)
	type result struct {
		j   Job
		err error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, worker := range []*Worker{first, second} {
		wg.Add(1)
		go func(w *Worker) {
			defer wg.Done()
			j, err := w.claim(ctx)
			results <- result{j, err}
		}(worker)
	}
	wg.Wait()
	close(results)
	jobs := make([]Job, 0, 2)
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		jobs = append(jobs, r.j)
	}
	if len(jobs) != 2 || jobs[0].ID == jobs[1].ID || jobs[0].leaseToken == jobs[1].leaseToken || jobs[0].StoreID == jobs[1].StoreID {
		t.Fatal("concurrent claims failed identity/lease isolation")
	}
	if _, err := first.claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unexpected third claim: %v", err)
	}
	old := jobs[0]
	mustExec(t, ctx, p, `UPDATE app.meli_notification_jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, old.ID)
	replacement, err := second.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.ID != old.ID || replacement.leaseToken == old.leaseToken {
		t.Fatal("expired lease was not fenced")
	}
	resource := VerifiedResource{
		Topic: old.Topic, ResourceID: old.ResourceID, SellerID: old.NotificationUserID,
		Apply: func(context.Context, LocalWriter) error {
			return errors.New("stale token must never reach Apply")
		},
	}
	if err := first.finish(ctx, old, resource); !errors.Is(err, errLeaseLost) {
		t.Fatalf("old token finish=%v", err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1 AND lease_token=$2`, replacement.ID, replacement.leaseToken)
	for _, j := range []Job{replacement, jobs[1]} {
		r := VerifiedResource{
			Topic: j.Topic, ResourceID: j.ResourceID, SellerID: j.NotificationUserID,
			Apply: func(context.Context, LocalWriter) error { return nil },
		}
		if err := second.finish(ctx, j, r); err != nil {
			t.Fatal(err)
		}
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id IN ('991001','991002')`)
	t.Log("PERF-F1 parallel claims, no double claim, expired token fence and completion PASS")
}
