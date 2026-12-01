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
	page.Paging.Total = new(int)
	*page.Paging.Total = 3
	if err := s.stageListingTaskPage(ctx, restarted, row, page); err != nil {
		t.Fatal(err)
	}
	last := claim()
	if err := s.stageListingTaskPage(ctx, last, row, listingScanPage{Seller: json.Number(seller), IDs: []string{}}); err != nil {
		t.Fatal(err)
	}
	status, err = s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.Total == nil || *status.Total != 3 || status.Processed != 0 || status.State != "queued" || !status.ScanComplete {
		t.Fatalf("discovery must not count as completed detail sync: %+v, %v", status, err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid`, id).Scan(&count); err != nil || count != 3 {
		t.Fatalf("deduplication: count=%d err=%v", count, err)
	}
}

func TestListingTaskEmptyScanPageDoesNotCompleteAheadOfReportedTotal(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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

	const reportedTotal = 1250
	ids := make([]string, 50)
	for i := range ids {
		ids[i] = fmt.Sprintf("CBT%d", i+1)
	}
	claim := func() listingTaskClaim {
		t.Helper()
		if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
			t.Fatal(err)
		}
		c, err := s.claimListingTask(ctx)
		if err != nil || c.ID != id {
			t.Fatalf("claim fixture task: same=%t err=%v", c.ID == id, err)
		}
		return c
	}

	for attempt := 1; attempt <= 3; attempt++ {
		first := claim()
		page := listingScanPage{Seller: json.Number(seller), ScrollID: fmt.Sprintf("cursor-%d", attempt), IDs: ids}
		page.Paging.Total = new(int)
		*page.Paging.Total = reportedTotal
		if err := s.stageListingTaskPage(ctx, first, row, page); err != nil {
			t.Fatal(err)
		}

		emptyClaim := claim()
		empty := listingScanPage{Seller: json.Number(seller), IDs: []string{}}
		empty.Paging.Total = new(int)
		*empty.Paging.Total = reportedTotal
		if err := s.stageListingTaskPage(ctx, emptyClaim, row, empty); err != nil {
			t.Fatal(err)
		}

		status, err := s.getListingTaskStatus(ctx, owner, store, scope)
		if err != nil {
			t.Fatal(err)
		}
		if status.ScanComplete || status.Discovered != len(ids) || status.Total == nil || *status.Total != reportedTotal ||
			status.ErrorCode != "listing_scan_incomplete" {
			t.Fatalf("empty page must not complete with outstanding reported items: %+v", status)
		}
		if attempt < 3 {
			if status.State != "retry_wait" {
				t.Fatalf("incomplete scan attempt %d should restart: %+v", attempt, status)
			}
			var retries int
			if err := db.QueryRow(ctx, `SELECT incomplete_scan_retries FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&retries); err != nil || retries != attempt {
				t.Fatalf("incomplete scan retry count: got=%d want=%d err=%v", retries, attempt, err)
			}
			continue
		}
		if status.State != "needs_review" || status.Review == nil || status.Review.Reason != "listing_scan_incomplete" {
			t.Fatalf("repeated incomplete scans must stop for review: %+v", status)
		}
	}

	restarted, err := s.restartListingTask(ctx, owner, store, scope)
	if err != nil || restarted != id {
		t.Fatalf("explicit restart after scan-integrity review: id=%s restarted=%s err=%v", id, restarted, err)
	}
	status, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.State != "queued" || status.ScanComplete || status.Review != nil {
		t.Fatalf("manual restart must clear the scan-integrity review: %+v err=%v", status, err)
	}
	var retries int
	if err := db.QueryRow(ctx, `SELECT incomplete_scan_retries FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&retries); err != nil || retries != 0 {
		t.Fatalf("manual restart did not reset incomplete scan retry budget: retries=%d err=%v", retries, err)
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

func TestListingTaskAmbiguousScanRetryRestartsCursor(t *testing.T) {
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
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	claim, err := s.claimListingTask(ctx)
	if err != nil || claim.ID != id {
		t.Fatalf("claim task: same=%t err=%v", claim.ID == id, err)
	}
	if err := s.stageListingTaskPage(ctx, claim, row, listingScanPage{
		Seller: json.Number(seller), ScrollID: "scroll-before-timeout", IDs: []string{"CBT101", "CBT102"},
	}); err != nil {
		t.Fatal(err)
	}
	claim, err = s.claimListingTask(ctx)
	if err != nil || claim.ID != id || claim.ScrollID != "scroll-before-timeout" {
		t.Fatalf("claim continuation: %+v err=%v", claim, err)
	}
	timing := &listingGETTiming{failedPhase: "response_headers"}
	if err := s.handleListingTaskFailure(ctx, claim, row, ErrListingTransport, timing); err != nil {
		t.Fatal(err)
	}
	var state, scroll string
	var restarts, items int
	var hasTotal bool
	if err := db.QueryRow(ctx, `SELECT state,scroll_id,scan_restarts,reported_total IS NOT NULL,
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid)
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).
		Scan(&state, &scroll, &restarts, &hasTotal, &items); err != nil {
		t.Fatal(err)
	}
	if state != "retry_wait" || scroll != "" || restarts != 1 || hasTotal || items != 2 {
		t.Fatalf("ambiguous cursor was not safely reset: state=%s scroll=%q restarts=%d total=%t items=%d",
			state, scroll, restarts, hasTotal, items)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	retry, err := s.claimListingTask(ctx)
	if err != nil || retry.ID != id || retry.ScrollID != "" || retry.Reclaimed {
		t.Fatalf("retry did not start a fresh scan: %+v err=%v", retry, err)
	}
	if err := s.stageListingTaskPage(ctx, retry, row, listingScanPage{
		Seller: json.Number(seller), ScrollID: "fresh-scroll", IDs: []string{"CBT102", "CBT103"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid`, id).Scan(&items); err != nil || items != 3 {
		t.Fatalf("scan restart did not deduplicate IDs: items=%d err=%v", items, err)
	}
	claim, err = s.claimListingTask(ctx)
	if err != nil || claim.ID != id || claim.ScrollID != "fresh-scroll" {
		t.Fatalf("claim after safe rescan: %+v err=%v", claim, err)
	}
	timing = &listingGETTiming{httpStatus: http.StatusTooManyRequests, retryAfter: "3600", failedPhase: "http_status"}
	if err := s.handleListingTaskFailure(ctx, claim, row, ListingPlatformError(http.StatusTooManyRequests), timing); err != nil {
		t.Fatal(err)
	}
	var delaySeconds int
	if err := db.QueryRow(ctx, `SELECT state,scroll_id,scan_restarts,
		EXTRACT(EPOCH FROM (next_due_at-clock_timestamp()))::int,
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid)
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).
		Scan(&state, &scroll, &restarts, &delaySeconds, &items); err != nil {
		t.Fatal(err)
	}
	if state != "retry_wait" || scroll != "" || restarts != 2 || delaySeconds < 3500 || items != 3 {
		t.Fatalf("long 429 cooldown must preserve Retry-After and restart the expired cursor: state=%s scroll=%q restarts=%d delay=%d items=%d",
			state, scroll, restarts, delaySeconds, items)
	}
}

func TestListingTaskReviewCanBeRetriedWithoutSkipping(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s.cfg.ListingTasksEnabled = true
	scope := ListingScope{Site: "CBT"}
	id, err := s.startListingTask(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id,state)
		VALUES ($1::uuid,'CBT201','pending')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='needs_review',
		review='{"listing_id":"CBT201","reason":"detail_identity_mismatch","skippable":false}',
		error_code='detail_identity_mismatch' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	reviewStatus, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || reviewStatus.State != "needs_review" || reviewStatus.NeedsReview != 1 {
		t.Fatalf("pending review count was not exposed: %+v err=%v", reviewStatus, err)
	}
	monitorItems, err := s.ListListingTaskStatuses(ctx, owner)
	if err != nil || len(monitorItems) != 1 || monitorItems[0].NeedsReview != 1 {
		t.Fatalf("global Ding feed omitted the pending review count: %+v err=%v", monitorItems, err)
	}
	if err := s.SkipListingTaskItem(ctx, owner, store, scope, "CBT201"); !errors.Is(err, ErrListingReviewChanged) {
		t.Fatalf("non-skippable review was skipped: %v", err)
	}
	if err := s.RetryListingTaskReview(ctx, owner, store, scope, "CBT201"); err != nil {
		t.Fatal(err)
	}
	status, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.State != "queued" || status.Review != nil || status.Processed != 0 {
		t.Fatalf("review retry did not return the item to the queue: %+v err=%v", status, err)
	}
	var itemState string
	if err := db.QueryRow(ctx, `SELECT state FROM app.meli_listing_task_items
		WHERE task_id=$1::uuid AND listing_id='CBT201'`, id).Scan(&itemState); err != nil || itemState != "pending" {
		t.Fatalf("review retry skipped or lost the item: state=%s err=%v", itemState, err)
	}
}

func TestListingTaskStartIsIdempotentPerStoreAndScope(t *testing.T) {
	s, _, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s.cfg.ListingTasksEnabled = true

	global := ListingScope{Site: "CBT"}
	first, err := s.StartListingTask(ctx, owner, store, global)
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := s.StartListingTask(ctx, owner, store, global)
	if err != nil || duplicate != first {
		t.Fatalf("same scope created a duplicate task: first=%s duplicate=%s err=%v", first, duplicate, err)
	}

	local := ListingScope{Site: "MLB", Logistic: "remote"}
	other, err := s.StartListingTask(ctx, owner, store, local)
	if err != nil || other == "" || other == first {
		t.Fatalf("different site scope did not get its own task: first=%s other=%s err=%v", first, other, err)
	}
	items, err := s.ListListingTaskStatuses(ctx, owner)
	if err != nil || len(items) != 2 {
		t.Fatalf("expected exactly two explicitly-created scoped tasks, got %d err=%v", len(items), err)
	}
	if _, err := s.db.Exec(ctx, `UPDATE app.meli_listing_tasks
		SET state='failed',finished_at=clock_timestamp() WHERE id=$1::uuid`, first); err != nil {
		t.Fatal(err)
	}
	restarted, err := s.RestartListingTask(ctx, owner, store, global)
	if err != nil || restarted != first {
		t.Fatalf("failed task restart changed identity: got=%s want=%s err=%v", restarted, first, err)
	}
	repeated, err := s.RestartListingTask(ctx, owner, store, global)
	if err != nil || repeated != first {
		t.Fatalf("repeated restart did not return the active task: got=%s want=%s err=%v", repeated, first, err)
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
