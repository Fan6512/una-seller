package meli

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestListingTaskDurableScanCheckpoint(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.startListingTask(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.startListingTask(ctx, owner, store, scope)
	if err != nil || again != id {
		t.Fatalf("duplicate start: same=%t err=%v", again == id, err)
	}
	// The integration fixture owns only this task. Set its due time ahead
	// of other fixtures instead of deleting unrelated task rows.
	if _, err = db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity'
		WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	claim := func() listingTaskClaim {
		t.Helper()
		c, err := s.claimListingTask(ctx)
		if err != nil || c.ID != id {
			t.Fatalf("claim fixture task: same=%t err=%v", c.ID == id, err)
		}
		return c
	}
	first := claim()
	page := listingScanPage{Seller: json.Number(seller), ScrollID: "first", IDs: []string{"CBT1", "CBT2", "CBT2"}}
	if err := s.stageListingTaskPage(ctx, first, row, page); err != nil {
		t.Fatal(err)
	}
	status, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.ID != id || status.Total != nil || status.Processed != 0 || status.State != "queued" {
		t.Fatalf("unexpected staged status: %+v, %v", status, err)
	}
	second := claim()
	if second.ScrollID != "first" || second.Reclaimed {
		t.Fatal("committed scan checkpoint was not restored")
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks
		SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	recovered := claim()
	if !recovered.Reclaimed || recovered.LeaseToken == second.LeaseToken {
		t.Fatal("expired lease was not fenced")
	}
	if err := s.stageListingTaskPage(ctx, second, row, page); !errors.Is(err, errListingTaskLease) {
		t.Fatalf("stale worker accepted: %v", err)
	}
	if err := s.resetListingTaskScan(ctx, recovered, row); err != nil {
		t.Fatal(err)
	}
	restarted := claim()
	if restarted.ScrollID != "" || restarted.Reclaimed {
		t.Fatal("unknown scan outcome did not restart discovery")
	}
	page.ScrollID = "new"
	page.IDs = []string{"CBT1", "CBT2", "CBT3"}
	if err := s.stageListingTaskPage(ctx, restarted, row, page); err != nil {
		t.Fatal(err)
	}
	last := claim()
	if err := s.stageListingTaskPage(ctx, last, row, listingScanPage{Seller: json.Number(seller), IDs: []string{}}); err != nil {
		t.Fatal(err)
	}
	status, err = s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.Total == nil || *status.Total != 3 || status.Processed != 0 || status.State != "queued" {
		t.Fatalf("discovery must not count as completed detail sync: %+v, %v", status, err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid`, id).Scan(&count); err != nil || count != 3 {
		t.Fatalf("deduplication: count=%d err=%v", count, err)
	}
}
