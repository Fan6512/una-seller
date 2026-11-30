package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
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


func TestListingTaskWorkerCompletesAndPersistsListing(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	var seller string
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE id=$1::uuid`, store).Scan(&seller); err != nil {
		t.Fatal(err)
	}
	var unexpected atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Errorf("unexpected method or authorization")
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/marketplace/users/" + seller + "/items/search":
			if r.URL.Query().Get("search_type") != "scan" {
				t.Errorf("scan mode missing")
			}
			switch r.URL.Query().Get("scroll_id") {
			case "":
				_, _ = fmt.Fprintf(w, `{"seller_id":%s,"scroll_id":"next","results":["CBT100"],"paging":{"limit":50,"total":1}}`, seller)
			case "next":
				_, _ = fmt.Fprintf(w, `{"seller_id":%s,"results":[],"paging":{"limit":50,"total":1}}`, seller)
			default:
				unexpected.Add(1)
				http.Error(w, "unexpected scroll", http.StatusBadRequest)
			}
		case "/marketplace/items/CBT100":
			_, _ = fmt.Fprintf(w, `{"id":"CBT100","seller_id":%s,"site_id":"CBT","title":"Test item","status":"active"}`, seller)
		default:
			unexpected.Add(1)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = &http.Client{Transport: server.Client().Transport, Timeout: 12 * time.Second}

	scope := ListingScope{Site: "CBT"}
	id, err := s.startListingTask(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	for step := 0; step < 4; step++ {
		if err := s.runListingTaskStep(ctx); err != nil {
			t.Fatalf("worker step %d: %v", step+1, err)
		}
	}
	status, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.ID != id || status.State != "completed" ||
		status.Total == nil || *status.Total != 1 || status.Discovered != 1 ||
		status.Processed != 1 || status.Saved != 1 || status.Skipped != 0 {
		t.Fatalf("unexpected final task status: %+v, %v", status, err)
	}
	page, err := s.ListPublished(ctx, owner, store, scope, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0] == nil {
		t.Fatalf("published listing not persisted: items=%d err=%v", len(page.Items), err)
	}
	if unexpected.Load() != 0 {
		t.Fatalf("unexpected platform calls: %d", unexpected.Load())
	}
}

func TestListingTaskRestartPreservesDiscoveredItems(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	id, err := s.startListingTask(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id,state)
		VALUES ($1::uuid,'CBT1','saved'),($1::uuid,'CBT2','pending')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='failed',
		finished_at=clock_timestamp(),error_code='listing_scan_cursor_rejected'
		WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	restarted, err := s.restartListingTask(ctx, owner, store, scope)
	if err != nil || restarted != id {
		t.Fatalf("restart changed task identity: id=%s restarted=%s err=%v", id, restarted, err)
	}
	status, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.State != "queued" || status.ScanComplete || status.Discovered != 2 ||
		status.Processed != 1 || status.Saved != 1 {
		t.Fatalf("restart did not preserve committed item state: %+v, %v", status, err)
	}
}

func TestListingRetryDelay(t *testing.T) {
	if got := listingRetryDelay(3, ""); got != 8*time.Second {
		t.Fatalf("exponential backoff = %s, want 8s", got)
	}
	if got := listingRetryDelay(0, "5"); got != 5*time.Second {
		t.Fatalf("Retry-After = %s, want 5s", got)
	}
	if got := listingRetryDelay(0, "invalid"); got != time.Second {
		t.Fatalf("invalid Retry-After fallback = %s, want 1s", got)
	}
}
