package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
)

func insertListingTaskFixture(ctx context.Context, s *Service, owner, store string, scope ListingScope) (string, error) {
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return "", err
	}
	var id string
	err = s.db.QueryRow(ctx, `INSERT INTO app.meli_listing_tasks
		(store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id)
		VALUES ($1::uuid,$2::uuid,$3,$4,$5,$6) RETURNING id::text`,
		store, owner, row.sellerID, scope.Site, scope.Logistic, seller).Scan(&id)
	return id, err
}

func TestListingTaskSchemaPreflightRequiresNullableCursorTimestamp(t *testing.T) {
	s, db, _, _ := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := s.CheckListingTaskSchema(ctx); err != nil {
		t.Fatalf("migrated schema should pass startup preflight: %v", err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `ALTER TABLE app.meli_listing_tasks DROP COLUMN scroll_id_updated_at`); err != nil {
		t.Fatal(err)
	}
	if err := checkListingTaskSchema(ctx, tx); err == nil {
		t.Fatal("startup preflight accepted a missing scroll_id_updated_at column")
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE app.meli_listing_tasks ADD COLUMN scroll_id_updated_at text`); err != nil {
		t.Fatal(err)
	}
	if err := checkListingTaskSchema(ctx, tx); err == nil {
		t.Fatal("startup preflight accepted a text cursor timestamp")
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE app.meli_listing_tasks
		ALTER COLUMN scroll_id_updated_at TYPE timestamptz USING NULL::timestamptz`); err != nil {
		t.Fatal(err)
	}
	if err := checkListingTaskSchema(ctx, tx); err != nil {
		t.Fatalf("startup preflight rejected nullable timestamptz: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id_updated_at=clock_timestamp()
		WHERE scroll_id_updated_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE app.meli_listing_tasks
		ALTER COLUMN scroll_id_updated_at SET NOT NULL`); err != nil {
		t.Fatal(err)
	}
	if err := checkListingTaskSchema(ctx, tx); err == nil {
		t.Fatal("startup preflight accepted a non-nullable cursor timestamp")
	}
}

func TestListingCursorMigrationIsNoopAfterNormalization(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id, err := insertListingTaskFixture(ctx, s, owner, store, ListingScope{Site: "CBT"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks
		SET scroll_id='',scroll_id_updated_at=clock_timestamp() WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatalf("first migration re-apply: %v", err)
	}
	var firstXmin string
	var cursorTimestampNull bool
	if err := db.QueryRow(ctx, `SELECT xmin::text,scroll_id_updated_at IS NULL
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&firstXmin, &cursorTimestampNull); err != nil {
		t.Fatal(err)
	}
	if !cursorTimestampNull {
		t.Fatal("migration did not normalize the empty cursor timestamp")
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatalf("second migration re-apply: %v", err)
	}
	var secondXmin string
	if err := db.QueryRow(ctx, `SELECT xmin::text FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&secondXmin); err != nil {
		t.Fatal(err)
	}
	if secondXmin != firstXmin {
		t.Fatalf("re-applying cursor migration rewrote an already normalized row: first xmin=%s second xmin=%s", firstXmin, secondXmin)
	}
}

func TestListingTaskDurableScanCheckpoint(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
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
	if _, err := s.resetListingTaskScan(ctx, recovered, row); err != nil {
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

func TestListingTaskScanReusesSameScrollIDAcrossPages(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	requestScrollIDs := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/users/"+seller+"/items/search" ||
			r.URL.Query().Get("search_type") != "scan" || r.URL.Query().Has("offset") || r.URL.Query().Has("limit") {
			http.Error(w, "unexpected scan request", http.StatusBadRequest)
			return
		}
		scrollID := r.URL.Query().Get("scroll_id")
		requestScrollIDs <- scrollID
		call := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch call {
		case 1:
			if r.URL.Query().Has("scroll_id") {
				http.Error(w, "initial scan must not include a scroll_id", http.StatusBadRequest)
				return
			}
			_, _ = fmt.Fprintf(w, `{"seller_id":%s,"scroll_id":"stable-cursor","results":["CBT201"],"paging":{"total":2}}`, seller)
		case 2, 3:
			if scrollID != "stable-cursor" {
				http.Error(w, "continuation must reuse the original scroll_id", http.StatusBadRequest)
				return
			}
			if call == 2 {
				_, _ = fmt.Fprintf(w, `{"seller_id":%s,"scroll_id":"stable-cursor","results":["CBT202"],"paging":{"total":2}}`, seller)
			} else {
				_, _ = fmt.Fprintf(w, `{"seller_id":%s,"scroll_id":null,"results":[],"paging":{"total":2}}`, seller)
			}
		default:
			http.Error(w, "unexpected extra scan request", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL

	firstClaim, err := s.claimListingTask(ctx)
	if err != nil || firstClaim.ID != id {
		t.Fatalf("claim initial scan task: id=%s want=%s err=%v", firstClaim.ID, id, err)
	}
	firstPage, err := s.fetchListingScanPage(ctx, "synthetic_access", seller, firstClaim.ScrollID, &listingGETTiming{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.stageListingTaskPage(ctx, firstClaim, row, firstPage); err != nil {
		t.Fatal(err)
	}

	// Model elapsed time from the original cursor issuance. A subsequent page
	// using the same opaque cursor must not renew its five-minute upstream TTL.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks
		SET scroll_id_updated_at=clock_timestamp()-interval '2 minutes'
		WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	var originalCheckpoint time.Time
	if err := db.QueryRow(ctx, `SELECT scroll_id_updated_at FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&originalCheckpoint); err != nil {
		t.Fatal(err)
	}

	secondClaim, err := s.claimListingTask(ctx)
	if err != nil || secondClaim.ID != id || secondClaim.CursorStale || secondClaim.ScrollID != "stable-cursor" {
		t.Fatalf("claim second scan page: %+v err=%v", secondClaim, err)
	}
	secondPage, err := s.fetchListingScanPage(ctx, "synthetic_access", seller, secondClaim.ScrollID, &listingGETTiming{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.stageListingTaskPage(ctx, secondClaim, row, secondPage); err != nil {
		t.Fatal(err)
	}
	var afterSecondCheckpoint time.Time
	if err := db.QueryRow(ctx, `SELECT scroll_id_updated_at FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&afterSecondCheckpoint); err != nil {
		t.Fatal(err)
	}
	if !afterSecondCheckpoint.Equal(originalCheckpoint) {
		t.Fatalf("same scroll_id refreshed its original expiry timestamp: before=%s after=%s", originalCheckpoint, afterSecondCheckpoint)
	}

	thirdClaim, err := s.claimListingTask(ctx)
	if err != nil || thirdClaim.ID != id || thirdClaim.CursorStale || thirdClaim.ScrollID != "stable-cursor" {
		t.Fatalf("claim terminal scan page: %+v err=%v", thirdClaim, err)
	}
	terminalPage, err := s.fetchListingScanPage(ctx, "synthetic_access", seller, thirdClaim.ScrollID, &listingGETTiming{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.stageListingTaskPage(ctx, thirdClaim, row, terminalPage); err != nil {
		t.Fatal(err)
	}

	wantScrollIDs := []string{"", "stable-cursor", "stable-cursor"}
	for i, want := range wantScrollIDs {
		if got := <-requestScrollIDs; got != want {
			t.Fatalf("scan request %d used scroll_id %q; want %q", i+1, got, want)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("scan made %d HTTP requests; want 3", calls.Load())
	}
	var scanComplete, cursorTimestampNull bool
	var scroll string
	var discovered int
	if err := db.QueryRow(ctx, `SELECT scan_complete,scroll_id,scroll_id_updated_at IS NULL,
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid)
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).
		Scan(&scanComplete, &scroll, &cursorTimestampNull, &discovered); err != nil {
		t.Fatal(err)
	}
	if !scanComplete || scroll != "" || !cursorTimestampNull || discovered != 2 {
		t.Fatalf("same-cursor scan did not finish cleanly: complete=%t scroll=%q cursor_null=%t discovered=%d",
			scanComplete, scroll, cursorTimestampNull, discovered)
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
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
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
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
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

func TestListingTaskScanDiscoversThousandItemCatalog(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	var seller string
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE id=$1::uuid`, store).Scan(&seller); err != nil {
		t.Fatal(err)
	}

	const catalogSize = 1025
	const pageLimit = 50
	catalog := make([]string, catalogSize)
	for i := range catalog {
		catalog[i] = fmt.Sprintf("CBT%d", i+1)
	}
	// 21 pages carry the whole catalog, then the worker asks for one more page
	// and receives the empty terminal response.
	const pageCount = 21
	pages := make([][]string, pageCount)
	next := 0
	for p := range pages {
		duplicates, repeated := 0, 0
		if p > 0 {
			// A scan may re-serve an earlier ID after the catalog shifts.
			duplicates = 1
		}
		if p == 10 {
			// A duplicate inside one page must not consume the page budget.
			repeated = 1
		}
		remaining := catalogSize - next
		if budget := pageLimit - duplicates - repeated; remaining > budget {
			remaining = budget
		}
		ids := append([]string{}, catalog[next:next+remaining]...)
		next += remaining
		if duplicates > 0 {
			ids = append(ids, catalog[:duplicates]...)
		}
		if repeated > 0 {
			ids = append(ids, ids[0])
		}
		pages[p] = ids
	}
	if next != catalogSize {
		t.Fatalf("page split left %d catalog IDs uncovered", catalogSize-next)
	}

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Errorf("scan must use the official authenticated GET")
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if r.URL.Path != "/marketplace/users/"+seller+"/items/search" {
			t.Errorf("unexpected scan path %q", r.URL.Path)
			http.Error(w, "unexpected path", http.StatusBadRequest)
			return
		}
		query := r.URL.Query()
		for key := range query {
			if key != "search_type" && key != "scroll_id" {
				t.Errorf("scan sent an unsupported parameter %q", key)
			}
		}
		if query.Get("search_type") != "scan" {
			t.Errorf("scan mode missing")
		}
		index := 0
		if scroll := query.Get("scroll_id"); scroll != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(scroll, "scroll-"))
			if err != nil || n < 1 || n > pageCount {
				t.Errorf("unexpected scan cursor %q", scroll)
				http.Error(w, "unexpected cursor", http.StatusBadRequest)
				return
			}
			index = n
		}
		w.Header().Set("Content-Type", "application/json")
		if index == pageCount {
			_, _ = fmt.Fprintf(w, `{"seller_id":%s,"results":[],"paging":{"limit":%d,"total":%d}}`,
				seller, pageLimit, catalogSize)
			return
		}
		results, err := json.Marshal(pages[index])
		if err != nil {
			t.Errorf("encode scan page: %v", err)
			http.Error(w, "encode failure", http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, `{"seller_id":%s,"scroll_id":"scroll-%d","results":%s,"paging":{"limit":%d,"total":%d}}`,
			seller, index+1, results, pageLimit, catalogSize)
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = &http.Client{Transport: server.Client().Transport, Timeout: 12 * time.Second}

	scope := ListingScope{Site: "CBT"}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	// Discovery only: detail GETs are covered by the worker test above.
	for step := 1; step <= pageCount+3; step++ {
		status, err := s.getListingTaskStatus(ctx, owner, store, scope)
		if err != nil {
			t.Fatal(err)
		}
		if status.ScanComplete {
			break
		}
		if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
			t.Fatal(err)
		}
		if err := s.runListingTaskStep(ctx); err != nil {
			t.Fatalf("discovery step %d: %v", step, err)
		}
	}

	status, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || !status.ScanComplete || status.Discovered != catalogSize ||
		status.Total == nil || *status.Total != catalogSize || status.Processed != 0 || status.State != "queued" {
		t.Fatalf("full catalog scan: %+v err=%v", status, err)
	}
	if got := int(requests.Load()); got != pageCount+1 {
		t.Fatalf("scan stopped after %d requests, want %d", got, pageCount+1)
	}
	var items, lastItem, reported int
	var complete bool
	if err := db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid),
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid AND listing_id=$2),
		COALESCE(t.reported_total,-1),t.scan_complete
		FROM app.meli_listing_tasks t WHERE t.id=$1::uuid`, id, catalog[catalogSize-1]).
		Scan(&items, &lastItem, &reported, &complete); err != nil {
		t.Fatal(err)
	}
	if items != catalogSize || lastItem != 1 {
		t.Fatalf("discovery truncated or duplicated: items=%d want=%d last=%d", items, catalogSize, lastItem)
	}
	if !complete || reported != catalogSize {
		t.Fatalf("persisted scan state: complete=%t reported_total=%d want=%d", complete, reported, catalogSize)
	}
}

func TestListingTaskRestartPreservesDiscoveredItems(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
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
	repeated, err := s.restartListingTask(ctx, owner, store, scope)
	if err != nil || repeated != id {
		t.Fatalf("repeated restart did not return the active task: id=%s repeated=%s err=%v", id, repeated, err)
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
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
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
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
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
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET nickname='Official store',display_name='墨西哥主店' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	monitorItems, err := s.ListListingTaskStatuses(ctx, owner)
	if err != nil || len(monitorItems) != 1 || monitorItems[0].NeedsReview != 1 || monitorItems[0].StoreNickname != "墨西哥主店" {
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

func TestListingWorkerClaimsAtMostTwoDifferentScopes(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes',marketplaces=$2::jsonb
		WHERE id=$1::uuid`, store, `[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987655,"site_id":"MLM","logistic_type":"remote"},{"user_id":987656,"site_id":"MLA","logistic_type":"remote"}]`); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []ListingScope{{Site: "MLB", Logistic: "remote"}, {Site: "MLM", Logistic: "remote"}, {Site: "MLA", Logistic: "remote"}} {
		if _, err := insertListingTaskFixture(ctx, s, owner, store, scope); err != nil {
			t.Fatal(err)
		}
	}
	s.listingWorkerRequests.interval = 20 * time.Millisecond
	entered := make(chan string, 3)
	release := make(chan struct{})
	var active, maxActive atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seller := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/marketplace/users/"), "/items/search")
		n := active.Add(1)
		defer active.Add(-1)
		for old := maxActive.Load(); n > old && !maxActive.CompareAndSwap(old, n); old = maxActive.Load() {
		}
		entered <- seller
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"seller_id":%s,"results":[],"paging":{"limit":50,"total":0}}`, seller)
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = server.Client()
	done := make(chan struct{})
	go func() {
		s.RunListingWorker(ctx, nil)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	readEntered := func() string {
		t.Helper()
		select {
		case seller := <-entered:
			return seller
		case <-ctx.Done():
			t.Fatal("worker did not enter provider request")
			return ""
		}
	}
	first, second := readEntered(), readEntered()
	if first == second {
		t.Fatal("same scope entered twice")
	}
	var running, queued int
	if err := db.QueryRow(ctx, `SELECT count(*) FILTER(WHERE state='running'),count(*) FILTER(WHERE state='queued')
		FROM app.meli_listing_tasks WHERE store_id=$1::uuid`, store).Scan(&running, &queued); err != nil {
		t.Fatal(err)
	}
	if running != 2 || queued != 1 {
		t.Fatalf("expected 2 running and 1 queued, got %d/%d", running, queued)
	}
	close(release)
	third := readEntered()
	if third == first || third == second {
		t.Fatal("third scope was not serviced")
	}
	for {
		var completed int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_tasks WHERE store_id=$1::uuid AND state='completed'`, store).Scan(&completed); err != nil {
			t.Fatal(err)
		}
		if completed == 3 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("three tasks did not complete")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if maxActive.Load() != 2 {
		t.Fatalf("provider concurrency = %d, want 2", maxActive.Load())
	}
}

func TestListingWorkerSharedCooldownPreservesOtherScope(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes',marketplaces=$2::jsonb
		WHERE id=$1::uuid`, store, `[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987655,"site_id":"MLM","logistic_type":"remote"},{"user_id":987656,"site_id":"MLA","logistic_type":"remote"}]`); err != nil {
		t.Fatal(err)
	}
	a, err := insertListingTaskFixture(ctx, s, owner, store, ListingScope{Site: "MLB", Logistic: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := insertListingTaskFixture(ctx, s, owner, store, ListingScope{Site: "MLM", Logistic: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	stale, err := insertListingTaskFixture(ctx, s, owner, store, ListingScope{Site: "MLA", Logistic: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, a); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{b, stale} {
		if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id='old-cursor',scroll_id_updated_at=clock_timestamp(),reported_total=2,
			next_due_at=clock_timestamp()+interval '1 hour',updated_at=clock_timestamp(),consecutive_failures=2 WHERE id=$1::uuid`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id) VALUES($1::uuid,'CBT101')`, id); err != nil {
			t.Fatal(err)
		}
	}
	var calls, siblingCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/marketplace/users/987655/items/search" {
			siblingCalls.Add(1)
			if r.URL.Query().Has("scroll_id") {
				t.Error("expired sibling cursor was sent to the provider")
				http.Error(w, "unexpected cursor", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"seller_id":987655,"scroll_id":"new-cursor","results":["CBT101"],"paging":{"total":2}}`)
			return
		}
		if r.URL.Path != "/marketplace/users/987654/items/search" {
			t.Error("unexpected scope request")
			http.Error(w, "unexpected scope", http.StatusBadRequest)
			return
		}
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = server.Client()
	if err := s.runListingTaskStep(ctx); err != nil {
		t.Fatal(err)
	}
	var originalCheckpoint time.Time
	if err := db.QueryRow(ctx, `SELECT scroll_id_updated_at FROM app.meli_listing_tasks WHERE id=$1::uuid`, b).Scan(&originalCheckpoint); err != nil {
		t.Fatal(err)
	}
	// The second scope has already been claimed when the other request's
	// cooldown becomes visible at the request gate.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, b); err != nil {
		t.Fatal(err)
	}
	if err := s.runListingTaskStep(ctx); err != nil {
		t.Fatal(err)
	}
	var state, scroll, code string
	var failures, restarts, expiryRestarts, items, total int
	var released, delayed bool
	var checkpoint time.Time
	if err := db.QueryRow(ctx, `SELECT state,scroll_id,error_code,consecutive_failures,scan_restarts,cursor_expiry_restarts,
		scroll_id_updated_at,reported_total,lease_token IS NULL AND lease_until IS NULL,next_due_at>clock_timestamp()+interval '9 minutes',
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid)
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, b).Scan(&state, &scroll, &code, &failures, &restarts, &expiryRestarts,
		&checkpoint, &total, &released, &delayed, &items); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || state != "retry_wait" || scroll != "old-cursor" || code != "listing_worker_deferred" ||
		failures != 2 || restarts != 0 || expiryRestarts != 0 || !checkpoint.Equal(originalCheckpoint) || total != 2 ||
		!released || !delayed || items != 1 {
		t.Fatalf("unsent deferred scope lost its checkpoint: state=%s code=%s failures=%d restarts=%d expiry=%d total=%d released=%t delayed=%t items=%d calls=%d",
			state, code, failures, restarts, expiryRestarts, total, released, delayed, items, calls.Load())
	}
	if worked, err := s.runListingTaskStepWithLogger(ctx, nil); err != nil || worked {
		t.Fatalf("claimed a task before its cooldown elapsed: worked=%t err=%v", worked, err)
	}
	// Simulate elapsed cooldown without sleeping ten minutes. An unclaimed
	// scope's old cursor must be reset before any provider request.
	s.listingWorkerRequests.mu.Lock()
	s.listingWorkerRequests.cooldownUntil = time.Now().Add(-time.Second)
	s.listingWorkerRequests.mu.Unlock()
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity',
		scroll_id_updated_at=clock_timestamp()-interval '3 minutes 30 seconds',
		updated_at=clock_timestamp() WHERE id=$1::uuid`, stale); err != nil {
		t.Fatal(err)
	}
	if err := s.runListingTaskStep(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT state,scroll_id,scan_restarts,
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid)
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, stale).Scan(&state, &scroll, &restarts, &items); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || state != "queued" || scroll != "" || restarts != 1 || items != 1 {
		t.Fatalf("stale cursor was reused: state=%s restarts=%d items=%d calls=%d", state, restarts, items, calls.Load())
	}

	// Keep the third scope out of the remaining scenario.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at=clock_timestamp()+interval '1 hour' WHERE id=$1::uuid`, stale); err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 3; round++ {
		if round > 1 {
			// B obtains a new cursor; A then triggers another real 429 before
			// B's continuation can be sent.
			if err := s.runListingTaskStep(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, a); err != nil {
				t.Fatal(err)
			}
			if err := s.runListingTaskStep(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.runListingTaskStep(ctx); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow(ctx, `SELECT state,scroll_id,cursor_expiry_restarts FROM app.meli_listing_tasks WHERE id=$1::uuid`, b).
				Scan(&state, &scroll, &expiryRestarts); err != nil {
				t.Fatal(err)
			}
			if state != "retry_wait" || scroll != "new-cursor" || expiryRestarts != round-1 {
				t.Fatalf("round %d defer: state=%s expiry=%d", round, state, expiryRestarts)
			}
		}
		// Advance persisted age and due time together; never sleep 600s in CI.
		s.listingWorkerRequests.mu.Lock()
		s.listingWorkerRequests.cooldownUntil = time.Now().Add(-time.Second)
		s.listingWorkerRequests.mu.Unlock()
		if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity',
			scroll_id_updated_at=clock_timestamp()-interval '10 minutes' WHERE id=$1::uuid`, b); err != nil {
			t.Fatal(err)
		}
		before := calls.Load()
		if err := s.runListingTaskStep(ctx); err != nil {
			t.Fatal(err)
		}
		status, err := s.getListingTaskStatus(ctx, owner, store, ListingScope{Site: "MLM", Logistic: "remote"})
		want := "queued"
		if round == 3 {
			want = "needs_review"
		}
		if err != nil || status.State != want || status.CursorExpiryRestarts != round || status.ScanRestarts != round ||
			status.Discovered != 1 || status.ScanComplete || status.Total != nil || calls.Load() != before {
			t.Fatalf("round %d stale recovery: status=%+v calls=%d before=%d err=%v", round, status, calls.Load(), before, err)
		}
		if round == 3 && (status.ErrorCode != "listing_scan_restart_limit" || status.Review == nil ||
			status.Review.Reason != "listing_scan_restart_limit" || status.Review.Skippable) {
			t.Fatalf("missing terminal expiry review: %+v", status)
		}
	}
	if worked, err := s.runListingTaskStepWithLogger(ctx, nil); err != nil || worked || calls.Load() != 5 || siblingCalls.Load() != 2 {
		t.Fatalf("terminal scope was reclaimed: worked=%t calls=%d sibling=%d err=%v", worked, calls.Load(), siblingCalls.Load(), err)
	}
}

func TestListingWorkerConcurrent429BlocksNewScope(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes',marketplaces=$2::jsonb
		WHERE id=$1::uuid`, store, `[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987655,"site_id":"MLM","logistic_type":"remote"},{"user_id":987656,"site_id":"MLA","logistic_type":"remote"}]`); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, 3)
	for i, scope := range []ListingScope{{Site: "MLB", Logistic: "remote"}, {Site: "MLM", Logistic: "remote"}, {Site: "MLA", Logistic: "remote"}} {
		id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at=clock_timestamp()-($2::int * interval '1 minute') WHERE id=$1::uuid`, id, 3-i); err != nil {
			t.Fatal(err)
		}
	}
	s.listingWorkerRequests.interval = 20 * time.Millisecond
	entered := make(chan string, 3)
	reject := make(chan struct{})
	accept := make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seller := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/marketplace/users/"), "/items/search")
		calls.Add(1)
		entered <- seller
		switch seller {
		case "987654":
			select {
			case <-reject:
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Retry-After", "600")
			w.WriteHeader(http.StatusTooManyRequests)
		case "987655":
			select {
			case <-accept:
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"seller_id":%s,"results":[],"paging":{"limit":50,"total":0}}`, seller)
		default:
			http.Error(w, "unexpected request during cooldown", http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = server.Client()
	done := make(chan struct{})
	go func() {
		s.RunListingWorker(ctx, nil)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case seller := <-entered:
			seen[seller] = true
		case <-ctx.Done():
			t.Fatal("two concurrent provider requests did not start")
		}
	}
	if !seen["987654"] || !seen["987655"] {
		t.Fatalf("unexpected initial scopes: %v", seen)
	}
	close(reject)
	waitState := func(id, want string, scanComplete bool) {
		t.Helper()
		for {
			var state string
			var complete bool
			if err := db.QueryRow(ctx, `SELECT state,scan_complete FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&state, &complete); err != nil {
				t.Fatal(err)
			}
			if state == want && complete == scanComplete {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("task did not reach %s/%t: %s/%t", want, scanComplete, state, complete)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	// A real 429 is persisted while the sibling's HTTP request is in flight.
	waitState(ids[0], "retry_wait", false)
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM app.meli_listing_tasks WHERE id=$1::uuid`, ids[1]).Scan(&state); err != nil || state != "running" {
		t.Fatalf("sibling request was not in flight: %s %v", state, err)
	}
	close(accept)
	waitState(ids[1], "queued", true)
	// The successful sibling checkpoint survives; the third scope is not
	// claimed or sent to the provider during the shared cooldown.
	select {
	case seller := <-entered:
		t.Fatalf("unexpected request during cooldown: %s", seller)
	case <-time.After(150 * time.Millisecond):
	}
	var untouched bool
	if err := db.QueryRow(ctx, `SELECT state='queued' AND lease_token IS NULL AND consecutive_failures=0 FROM app.meli_listing_tasks WHERE id=$1::uuid`, ids[2]).Scan(&untouched); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || !untouched {
		t.Fatalf("cooldown did not preserve queued scope: calls=%d untouched=%t", calls.Load(), untouched)
	}
}

func TestListingTaskRetryWaitCursorAgeControlsStaleness(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	row, _, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='retry_wait',
		scroll_id='short-retry-cursor',
		scroll_id_updated_at=clock_timestamp()-interval '2 minutes 59 seconds',
		next_due_at=clock_timestamp(),updated_at=clock_timestamp()-interval '10 minutes'
		WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	var checkpoint time.Time
	if err := db.QueryRow(ctx, `SELECT scroll_id_updated_at FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&checkpoint); err != nil {
		t.Fatal(err)
	}
	claim, err := s.claimListingTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if claim.CursorStale || claim.ScrollID != "short-retry-cursor" {
		t.Fatalf("fresh cursor was lost because task activity was old: stale=%t scroll=%q", claim.CursorStale, claim.ScrollID)
	}

	// A short provider 429 retry updates task activity, not the upstream cursor's age.
	timing := &listingGETTiming{httpStatus: http.StatusTooManyRequests, retryAfter: "60", failedPhase: "http_status"}
	if err := s.handleListingTaskFailure(ctx, claim, row, ListingPlatformError(http.StatusTooManyRequests), timing); err != nil {
		t.Fatal(err)
	}
	var afterRetry time.Time
	if err := db.QueryRow(ctx, `SELECT scroll_id_updated_at FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&afterRetry); err != nil {
		t.Fatal(err)
	}
	if !afterRetry.Equal(checkpoint) {
		t.Fatalf("retry changed cursor checkpoint time: before=%s after=%s", checkpoint, afterRetry)
	}

	// A 3m01s cursor is stale even when updated_at is fresh.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='retry_wait',
		scroll_id='aged-cursor',scroll_id_updated_at=clock_timestamp()-interval '3 minutes 1 second',
		next_due_at='-infinity',lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
		WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	aged, err := s.claimListingTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !aged.CursorStale {
		t.Fatal("cursor older than three minutes was not marked stale")
	}

	// Legacy cursors have no trustworthy checkpoint timestamp and must restart.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='retry_wait',
		scroll_id='legacy-cursor',scroll_id_updated_at=NULL,next_due_at='-infinity',
		lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
		WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	legacy, err := s.claimListingTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !legacy.CursorStale || legacy.ScrollID != "legacy-cursor" {
		t.Fatalf("legacy cursor without timestamp was not rejected: stale=%t scroll=%q", legacy.CursorStale, legacy.ScrollID)
	}
}

func TestListingTaskRetryDelayAtCursorSafetyWindowRestartsCursor(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	claim, err := s.claimListingTask(ctx)
	if err != nil || claim.ID != id {
		t.Fatalf("claim scan task: id=%s want=%s err=%v", claim.ID, id, err)
	}
	page := listingScanPage{Seller: json.Number(seller), ScrollID: "cursor-before-long-429", IDs: []string{"CBT901"}}
	page.Paging.Total = new(int)
	*page.Paging.Total = 1
	if err := s.stageListingTaskPage(ctx, claim, row, page); err != nil {
		t.Fatal(err)
	}
	retryClaim, err := s.claimListingTask(ctx)
	if err != nil || retryClaim.ID != id || retryClaim.ScrollID != page.ScrollID {
		t.Fatalf("claim cursor before 429: %+v err=%v", retryClaim, err)
	}
	timing := &listingGETTiming{
		httpStatus: http.StatusTooManyRequests, retryAfter: "210", failedPhase: "http_status",
	}
	if err := s.handleListingTaskFailure(ctx, retryClaim, row, ListingPlatformError(http.StatusTooManyRequests), timing); err != nil {
		t.Fatal(err)
	}
	var state, scroll string
	var cursorTimestampNull, totalNull bool
	var restarts, discovered, delaySeconds int
	if err := db.QueryRow(ctx, `SELECT state,scroll_id,scroll_id_updated_at IS NULL,reported_total IS NULL,
		scan_restarts,EXTRACT(EPOCH FROM (next_due_at-clock_timestamp()))::int,
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid)
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).
		Scan(&state, &scroll, &cursorTimestampNull, &totalNull, &restarts, &delaySeconds, &discovered); err != nil {
		t.Fatal(err)
	}
	if state != "retry_wait" || scroll != "" || !cursorTimestampNull || !totalNull ||
		restarts != 1 || delaySeconds < 200 || discovered != 1 {
		t.Fatalf("3m30s Retry-After did not safely reset the cursor: state=%s scroll=%q cursor_null=%t total_null=%t restarts=%d delay=%d discovered=%d",
			state, scroll, cursorTimestampNull, totalNull, restarts, delaySeconds, discovered)
	}
}

func TestListingTaskShutdownCleanupIsLeaseFenced(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id='shutdown-cursor',
		scroll_id_updated_at=clock_timestamp(),reported_total=1,next_due_at='-infinity'
		WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id)
		VALUES($1::uuid,'CBT101')`, id); err != nil {
		t.Fatal(err)
	}
	oldClaim, err := s.claimListingTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if oldClaim.ScrollID != "shutdown-cursor" {
		t.Fatalf("fixture cursor not claimed: %q", oldClaim.ScrollID)
	}
	if err := s.releaseListingTaskLeaseForShutdown(ctx, oldClaim); err != nil {
		t.Fatal(err)
	}
	var state, scroll string
	var leaseToken *string
	var cursorTimeNull, totalNull bool
	var restarts, items int
	if err := db.QueryRow(ctx, `SELECT state,scroll_id,scroll_id_updated_at IS NULL,reported_total IS NULL,
		scan_restarts,lease_token::text,
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid)
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).
		Scan(&state, &scroll, &cursorTimeNull, &totalNull, &restarts, &leaseToken, &items); err != nil {
		t.Fatal(err)
	}
	if state != "retry_wait" || scroll != "" || !cursorTimeNull || !totalNull ||
		restarts != 1 || leaseToken != nil || items != 1 {
		t.Fatalf("shutdown did not safely restart discovery: state=%s scroll=%q cursor_null=%t total_null=%t restarts=%d token=%v items=%d",
			state, scroll, cursorTimeNull, totalNull, restarts, leaseToken, items)
	}

	newClaim, err := s.claimListingTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if newClaim.LeaseToken == oldClaim.LeaseToken || newClaim.ScrollID != "" {
		t.Fatalf("reclaimed task reused old lease/cursor: old=%s new=%s scroll=%q",
			oldClaim.LeaseToken, newClaim.LeaseToken, newClaim.ScrollID)
	}
	// The old executor cannot release or alter the new worker's lease.
	if err := s.releaseListingTaskLeaseForShutdown(ctx, oldClaim); err != nil {
		t.Fatal(err)
	}
	var currentToken *string
	if err := db.QueryRow(ctx, `SELECT lease_token::text FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&currentToken); err != nil {
		t.Fatal(err)
	}
	if currentToken == nil || *currentToken != newClaim.LeaseToken {
		t.Fatalf("stale shutdown cleanup touched new lease: got=%v want=%s", currentToken, newClaim.LeaseToken)
	}

	// A completed scan is already in the detail phase. Shutdown must release
	// its lease without discarding scan totals or incrementing scan_restarts.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET scan_complete=true,reported_total=1
		WHERE id=$1::uuid AND lease_token=$2::uuid`, id, newClaim.LeaseToken); err != nil {
		t.Fatal(err)
	}
	if err := s.releaseListingTaskLeaseForShutdown(ctx, newClaim); err != nil {
		t.Fatal(err)
	}
	var scanComplete bool
	var total int
	if err := db.QueryRow(ctx, `SELECT state,scan_complete,reported_total,scan_restarts
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&state, &scanComplete, &total, &restarts); err != nil {
		t.Fatal(err)
	}
	if state != "retry_wait" || !scanComplete || total != 1 || restarts != 1 {
		t.Fatalf("detail-phase shutdown reset completed scan: state=%s complete=%t total=%d restarts=%d",
			state, scanComplete, total, restarts)
	}
}

func TestListingWorkerCancellationReleasesLeaseInPostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	scope := ListingScope{Site: "CBT"}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	_, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id='cancel-scroll',
		scroll_id_updated_at=clock_timestamp(),reported_total=2,next_due_at='-infinity'
		WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	// A previously completed detail must survive a canceled scan and its restart.
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id,state)
		VALUES($1::uuid,'CBT100','saved')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings
		(store_id,site_id,logistic_type,listing_id,details)
		VALUES($1::uuid,'CBT','','CBT100',jsonb_build_object('id','CBT100','seller_id',$2::text))`, store, seller); err != nil {
		t.Fatal(err)
	}

	// The fixture token is already expired, so authorization first performs a
	// real POST /oauth/token. That request carries a body; a handler that waits
	// for r.Context().Done() without consuming the body never sees the client
	// disconnect, because net/http starts its disconnect watcher only after the
	// request body reaches EOF. Serve the token exchange, then hold the real
	// listing GET open until the worker cancels it.
	requestEntered := make(chan struct{}, 1)
	requestAborted := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"synthetic_new_access","refresh_token":"synthetic_new_refresh","expires_in":10800}`))
			return
		}
		if r.URL.Path != "/marketplace/users/"+seller+"/items/search" {
			t.Errorf("unexpected provider request during cancellation test: %s", r.URL.Path)
			http.Error(w, "unexpected path", http.StatusBadRequest)
			return
		}
		if got := r.URL.Query().Get("scroll_id"); got != "cancel-scroll" {
			t.Errorf("worker did not use the persisted continuation cursor: %q", got)
		}
		requestEntered <- struct{}{}
		<-r.Context().Done()
		requestAborted <- struct{}{}
	}))
	defer func() {
		closed := make(chan struct{})
		go func() {
			server.Close()
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Error("provider server still holds an active connection after worker cancellation")
		}
	}()
	s.apiURL = server.URL
	s.client = server.Client()

	workerCtx, cancelWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		s.RunListingWorker(workerCtx, nil)
		close(workerDone)
	}()

	select {
	case <-requestEntered:
	case <-ctx.Done():
		t.Fatal("worker did not reach the in-flight provider request")
	}

	// Cancel while the continuation request is genuinely in flight. The
	// worker must discard the uncertain cursor, release its lease, and retain
	// both the staged ID and the already-saved listing detail.
	cancelWorker()
	select {
	case <-requestAborted:
	case <-time.After(5 * time.Second):
		t.Fatal("provider request context was not canceled after worker shutdown")
	}
	select {
	case <-workerDone:
	case <-time.After(7 * time.Second):
		t.Fatal("worker did not stop after cancellation and lease cleanup")
	}

	var state, errorCode, scroll string
	var cursorTimeNull, totalNull, released bool
	var restarts int
	if err := db.QueryRow(ctx, `SELECT state,error_code,scroll_id,scroll_id_updated_at IS NULL,
		reported_total IS NULL,scan_restarts,lease_token IS NULL AND lease_until IS NULL
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).
		Scan(&state, &errorCode, &scroll, &cursorTimeNull, &totalNull, &restarts, &released); err != nil {
		t.Fatal(err)
	}
	if state != "retry_wait" || errorCode != "listing_worker_shutdown" || scroll != "" ||
		!cursorTimeNull || !totalNull || restarts != 1 || !released {
		t.Fatalf("canceled scan was not safely restarted: state=%s code=%s scroll=%q cursor_null=%t total_null=%t restarts=%d released=%t",
			state, errorCode, scroll, cursorTimeNull, totalNull, restarts, released)
	}

	var itemState, savedSeller string
	if err := db.QueryRow(ctx, `SELECT i.state,COALESCE(p.details->>'seller_id','')
		FROM app.meli_listing_task_items i
		LEFT JOIN app.meli_published_listings p
			ON p.store_id=$2::uuid AND p.site_id='CBT' AND p.logistic_type='' AND p.listing_id=i.listing_id
		WHERE i.task_id=$1::uuid AND i.listing_id='CBT100'`, id, store).
		Scan(&itemState, &savedSeller); err != nil {
		t.Fatal(err)
	}
	if itemState != "saved" || savedSeller != seller {
		t.Fatalf("shutdown lost completed listing data: state=%s seller=%q want=%q", itemState, savedSeller, seller)
	}
}

// An unchanged cursor can hit the age limit on every pass even though each
// individual HTTP page succeeds. The third expiry must stop automatic work.
func TestListingTaskCursorExpiryRestartLimit(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	claim := func() listingTaskClaim {
		t.Helper()
		if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
			t.Fatal(err)
		}
		c, err := s.claimListingTask(ctx)
		if err != nil || c.ID != id {
			t.Fatalf("claim task: id=%s err=%v", c.ID, err)
		}
		return c
	}
	page := listingScanPage{Seller: json.Number(seller), ScrollID: "cursor", IDs: []string{"CBT901"}}
	page.Paging.Total = new(int)
	*page.Paging.Total = 2
	for i := 1; i <= 3; i++ {
		c := claim()
		if err := s.stageListingTaskPage(ctx, c, row, page); err != nil {
			t.Fatal(err)
		}
		status, err := s.getListingTaskStatus(ctx, owner, store, scope)
		if err != nil || status.CursorExpiryRestarts != i-1 {
			t.Fatalf("successful page cleared expiry budget: %+v err=%v", status, err)
		}
		var state string
		if i == 2 {
			// Long provider cooldown consumes the same budget as local expiry.
			c = claim()
			state, err = s.handleListingTaskFailureResult(ctx, c, row, ListingPlatformError(http.StatusTooManyRequests),
				&listingGETTiming{httpStatus: http.StatusTooManyRequests, retryAfter: "210", failedPhase: "http_status"})
		} else {
			if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id_updated_at=clock_timestamp()-interval '4 minutes' WHERE id=$1::uuid`, id); err != nil {
				t.Fatal(err)
			}
			c = claim()
			if !c.CursorStale {
				t.Fatal("expected expired cursor")
			}
			state, err = s.resetListingTaskScan(ctx, c, row)
		}
		wantState := "queued"
		if i == 2 {
			wantState = "retry_wait"
		} else if i == 3 {
			wantState = "needs_review"
		}
		if err != nil || state != wantState {
			t.Fatalf("expiry %d: state=%s err=%v", i, state, err)
		}
		status, err = s.getListingTaskStatus(ctx, owner, store, scope)
		if err != nil || status.State != wantState || status.CursorExpiryRestarts != i ||
			status.ScanRestarts != i || status.Discovered != 1 || status.ScanComplete || status.Total != nil {
			t.Fatalf("expiry %d status: %+v err=%v", i, status, err)
		}
	}
	status, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.ErrorCode != "listing_scan_restart_limit" || status.Review == nil ||
		status.Review.Reason != "listing_scan_restart_limit" || status.Review.Skippable {
		t.Fatalf("terminal expiry status: %+v err=%v", status, err)
	}
	items, err := s.ListListingTaskStatuses(ctx, owner)
	if err != nil || len(items) != 1 || items[0].ID != id || items[0].CursorExpiryRestarts != 3 || items[0].ScanRestarts != 3 {
		t.Fatalf("list status: %+v err=%v", items, err)
	}
	var cleared bool
	var incomplete int
	if err := db.QueryRow(ctx, `SELECT scroll_id='' AND scroll_id_updated_at IS NULL AND lease_token IS NULL AND lease_until IS NULL,
		incomplete_scan_retries FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&cleared, &incomplete); err != nil || !cleared || incomplete != 0 {
		t.Fatalf("terminal reset: cleared=%t incomplete=%d err=%v", cleared, incomplete, err)
	}
	restarted, err := s.restartListingTask(ctx, owner, store, scope)
	if err != nil || restarted != id {
		t.Fatalf("manual restart: id=%s err=%v", restarted, err)
	}
	status, err = s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.CursorExpiryRestarts != 0 || status.Discovered != 1 || status.State != "queued" {
		t.Fatalf("manual restart status: %+v err=%v", status, err)
	}
	// A proven terminal page, not a successful continuation, resets the budget.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET cursor_expiry_restarts=2 WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	c := claim()
	page.IDs = []string{"CBT902"}
	if err := s.stageListingTaskPage(ctx, c, row, page); err != nil {
		t.Fatal(err)
	}
	c = claim()
	if err := s.stageListingTaskPage(ctx, c, row, listingScanPage{Seller: json.Number(seller), IDs: []string{}}); err != nil {
		t.Fatal(err)
	}
	status, err = s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || !status.ScanComplete || status.CursorExpiryRestarts != 0 || status.Discovered != 2 || status.ErrorCode != "" {
		t.Fatalf("complete scan status: %+v err=%v", status, err)
	}
}

func TestListingTaskCursorExpiryLimitPreservesRetryAfter(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	row, _, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET cursor_expiry_restarts=2,
		scroll_id='last-cursor',scroll_id_updated_at=clock_timestamp(),next_due_at='-infinity'
		WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	claim, err := s.claimListingTask(ctx)
	if err != nil || claim.ID != id {
		t.Fatalf("claim: id=%s err=%v", claim.ID, err)
	}
	state, err := s.handleListingTaskFailureResult(ctx, claim, row, ListingPlatformError(http.StatusTooManyRequests),
		&listingGETTiming{httpStatus: http.StatusTooManyRequests, retryAfter: "210", failedPhase: "http_status"})
	if err != nil || state != "needs_review" {
		t.Fatalf("third expiry after 429: state=%s err=%v", state, err)
	}
	var due time.Time
	if err := db.QueryRow(ctx, `SELECT next_due_at FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&due); err != nil {
		t.Fatal(err)
	}
	restarted, err := s.restartListingTask(ctx, owner, store, scope)
	if err != nil || restarted != id {
		t.Fatalf("restart: id=%s err=%v", restarted, err)
	}
	var after time.Time
	var restarts int
	if err := db.QueryRow(ctx, `SELECT next_due_at,cursor_expiry_restarts FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&after, &restarts); err != nil {
		t.Fatal(err)
	}
	if !after.Equal(due) || time.Until(after) < 200*time.Second || restarts != 0 {
		t.Fatalf("manual restart shortened Retry-After or retained budget: due=%s after=%s restarts=%d", due, after, restarts)
	}
}

func TestListingWorkerShortDeferKeepsFreshCursor(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := ListingScope{Site: "CBT"}
	id, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	_, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id='fresh-cursor',
		scroll_id_updated_at=clock_timestamp(),reported_total=1,next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id) VALUES($1::uuid,'CBT101')`, id); err != nil {
		t.Fatal(err)
	}
	var checkpoint time.Time
	if err := db.QueryRow(ctx, `SELECT scroll_id_updated_at FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&checkpoint); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("scroll_id") != "fresh-cursor" {
			t.Error("short deferral lost the valid continuation")
			http.Error(w, "unexpected cursor", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"seller_id":%s,"results":[],"paging":{"total":1}}`, seller)
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = server.Client()
	s.listingWorkerRequests.cooldownFor(5 * time.Second)
	if err := s.runListingTaskStep(ctx); err != nil {
		t.Fatal(err)
	}
	var preserved bool
	if err := db.QueryRow(ctx, `SELECT state='retry_wait' AND scroll_id='fresh-cursor'
		AND scroll_id_updated_at=$2 AND reported_total=1 AND scan_restarts=0 AND cursor_expiry_restarts=0
		AND consecutive_failures=0 AND lease_token IS NULL AND lease_until IS NULL AND next_due_at>clock_timestamp()
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id, checkpoint).Scan(&preserved); err != nil || !preserved || calls.Load() != 0 {
		t.Fatalf("short defer: preserved=%t calls=%d err=%v", preserved, calls.Load(), err)
	}
	s.listingWorkerRequests.mu.Lock()
	s.listingWorkerRequests.cooldownUntil = time.Now().Add(-time.Second)
	s.listingWorkerRequests.mu.Unlock()
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.runListingTaskStep(ctx); err != nil {
		t.Fatal(err)
	}
	status, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || !status.ScanComplete || status.ScanRestarts != 0 || status.CursorExpiryRestarts != 0 ||
		status.Discovered != 1 || calls.Load() != 1 {
		t.Fatalf("fresh continuation: status=%+v calls=%d err=%v", status, calls.Load(), err)
	}
}
