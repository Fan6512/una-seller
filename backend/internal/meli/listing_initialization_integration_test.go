package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestListingInitializationCreatesOneChildPerVerifiedSiteScope(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s.cfg.ListingTasksEnabled = true

	markets := `[
		{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},
		{"user_id":987655,"site_id":"MLC","logistic_type":"remote"},
		{"user_id":987656,"site_id":"MLM","logistic_type":"cross_docking"}
	]`
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET marketplaces=$2::jsonb,marketplaces_status='verified' WHERE id=$1::uuid`, store, markets); err != nil {
		t.Fatal(err)
	}
	var before int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_tasks WHERE store_id=$1::uuid`, store).Scan(&before); err != nil || before != 0 {
		t.Fatalf("reading/binding the store must not create child tasks: count=%d err=%v", before, err)
	}

	runID, err := s.StartListingInitialization(ctx, owner, store)
	if err != nil || runID == "" {
		t.Fatalf("start all-site initialization: run=%s err=%v", runID, err)
	}
	duplicate, err := s.StartListingInitialization(ctx, owner, store)
	if err != nil || duplicate != runID {
		t.Fatalf("duplicate click created another parent run: first=%s duplicate=%s err=%v", runID, duplicate, err)
	}
	status, err := s.GetListingInitializationStatus(ctx, owner, store)
	if err != nil {
		t.Fatal(err)
	}
	if status.ID != runID || status.State != "queued" || status.TotalScopes != 3 || status.ScopesChanged ||
		status.ActiveScopes != 3 || status.CompletedScopes != 0 || len(status.Items) != 3 {
		t.Fatalf("unexpected parent initialization status: %+v", status)
	}
	seen := map[string]bool{}
	for _, item := range status.Items {
		seen[item.Site+"/"+item.Logistic] = true
	}
	for _, scope := range []string{"MLB/remote", "MLC/remote", "MLM/cross_docking"} {
		if !seen[scope] {
			t.Fatalf("missing child task for verified scope %s: %+v", scope, status.Items)
		}
	}
	var tasks, children int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_tasks WHERE store_id=$1::uuid`, store).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_sync_run_tasks WHERE run_id=$1::uuid`, runID).Scan(&children); err != nil {
		t.Fatal(err)
	}
	if tasks != 3 || children != 3 {
		t.Fatalf("expected three independent site child tasks: tasks=%d children=%d", tasks, children)
	}

	// A completed site must remain in the global Ding aggregate while another
	// child from the same parent run is still active, even after the recent-
	// completion window. Otherwise progress would shrink as sites finish.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks
		SET state='completed',scan_complete=true,
			finished_at=clock_timestamp()-interval '11 minutes',
			updated_at=clock_timestamp()-interval '11 minutes'
		WHERE store_id=$1::uuid AND site_id='MLB' AND logistic_type='remote'`, store); err != nil {
		t.Fatal(err)
	}
	monitorItems, err := s.ListListingTaskStatuses(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(monitorItems) != 3 {
		t.Fatalf("global monitor must retain all parent children while any child is active: got %d tasks", len(monitorItems))
	}
	completed, active := 0, 0
	for _, item := range monitorItems {
		if item.RunID != runID || item.RunTotalScopes != 3 {
			t.Fatalf("global monitor lost parent run evidence: got run=%q scopes=%d want run=%q scopes=3", item.RunID, item.RunTotalScopes, runID)
		}
		if item.State == "completed" {
			completed++
		}
		if item.State == "queued" {
			active++
		}
	}
	if completed != 1 || active != 2 {
		t.Fatalf("unexpected parent child states in Ding feed: completed=%d queued=%d", completed, active)
	}

	// A capped or otherwise partial response must still carry the original
	// immutable parent scope count, never the number of returned children.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_sync_runs SET total_scopes=4 WHERE id=$1::uuid`, runID); err != nil {
		t.Fatal(err)
	}
	incomplete, err := s.ListListingTaskStatuses(ctx, owner)
	if err != nil || len(incomplete) != 3 {
		t.Fatalf("partial monitor evidence: %+v err=%v", incomplete, err)
	}
	for _, item := range incomplete {
		if item.RunTotalScopes != 4 {
			t.Fatalf("parent count was inferred from returned rows: %+v", item)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_sync_runs SET total_scopes=3 WHERE id=$1::uuid`, runID); err != nil {
		t.Fatal(err)
	}

	// A reverified mapping change must not silently reuse an old parent run
	// that omits a newly enabled site or points at an old child seller.
	changedMarkets := `[
		{"user_id":987657,"site_id":"MLA","logistic_type":"remote"},
		{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},
		{"user_id":987656,"site_id":"MLM","logistic_type":"cross_docking"}
	]`
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET marketplaces=$2::jsonb,marketplaces_status='verified' WHERE id=$1::uuid`, store, changedMarkets); err != nil {
		t.Fatal(err)
	}
	staleStatus, err := s.GetListingInitializationStatus(ctx, owner, store)
	if err != nil || staleStatus.ID != runID || !staleStatus.ScopesChanged {
		t.Fatalf("expected stale scope marker: status=%+v err=%v", staleStatus, err)
	}
	original := make(map[string]string)
	for _, item := range staleStatus.Items {
		original[item.Site] = item.ID
	}
	if err := s.scheduleListingContinuity(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := s.GetListingInitializationStatus(ctx, owner, store)
	if err != nil || current.ID != runID || current.ScopesChanged || len(current.Items) != 3 {
		t.Fatalf("expected current verified scopes: status=%+v err=%v", current, err)
	}
	for _, item := range current.Items {
		if (item.Site == "MLB" || item.Site == "MLM") && original[item.Site] != item.ID {
			t.Fatalf("unchanged scope lost its checkpoint: %+v", item)
		}
	}
	var runs, taskCount int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM app.meli_listing_sync_runs WHERE store_id=$1),
		(SELECT count(*) FROM app.meli_listing_tasks WHERE store_id=$1)`, store).Scan(&runs, &taskCount); err != nil || runs != 1 || taskCount != 4 {
		t.Fatalf("want one parent and four retained tasks: runs=%d tasks=%d err=%v", runs, taskCount, err)
	}
}

func TestListingInitializationStatusRetainsRunAfterParentSellerChanges(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s.cfg.ListingTasksEnabled = true
	markets := `[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]`
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET marketplaces=$2::jsonb,marketplaces_status='verified' WHERE id=$1::uuid`, store, markets); err != nil {
		t.Fatal(err)
	}
	runID, err := s.StartListingInitialization(ctx, owner, store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET seller_id='987999999' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	status, err := s.GetListingInitializationStatus(ctx, owner, store)
	if err != nil || status.ID != runID || !status.ScopesChanged || len(status.Items) != 1 {
		t.Fatalf("parent seller rebind must preserve old run progress and mark it stale: status=%+v err=%v", status, err)
	}
	if _, err := s.StartListingInitialization(ctx, owner, store); err != ErrListingAuthorizationChanged {
		t.Fatalf("new seller mapping must not reuse an active old-seller task: %v", err)
	}
}

func TestListingInitializationRequiresVerifiedMappings(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s.cfg.ListingTasksEnabled = true
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces_status='unverified' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartListingInitialization(ctx, owner, store); err != ErrSiteNotAuthorized {
		t.Fatalf("unverified mapping must not start an all-site run: %v", err)
	}
	var runs, tasks int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_sync_runs WHERE store_id=$1::uuid`, store).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_tasks WHERE store_id=$1::uuid`, store).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if runs != 0 || tasks != 0 {
		t.Fatalf("unverified store created work: runs=%d tasks=%d", runs, tasks)
	}
}

func TestListingInitializationWorkerCompletesAllScopes(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s.cfg.ListingTasksEnabled = true
	markets := `[
		{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},
		{"user_id":987655,"site_id":"MLC","logistic_type":"remote"},
		{"user_id":987656,"site_id":"MLM","logistic_type":"remote"}
	]`
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET marketplaces=$2::jsonb,marketplaces_status='verified',
		    access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store, markets); err != nil {
		t.Fatal(err)
	}

	// Seed prior positive evidence on both listings. A full malformed tag
	// response must preserve it; an explicit [] on another listing clears it.
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings
		(store_id,site_id,logistic_type,listing_id,details) VALUES
		($1::uuid,'MLB','remote','MLB100','{"id":"MLB100","seller_id":987654,"tags":["dynamic_standard_price"]}'),
		($1::uuid,'MLM','remote','MLM100','{"id":"MLM100","seller_id":987656,"tags":["dynamic_standard_price"]}')`, store); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected method or authorization")
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		for _, scope := range []struct {
			seller, item, site string
		}{
			{"987654", "MLB100", "MLB"},
			{"987655", "", "MLC"},
			{"987656", "MLM100", "MLM"},
		} {
			if r.URL.Path == "/marketplace/users/"+scope.seller+"/items/search" {
				q := r.URL.Query()
				cursor := q.Get("scroll_id")
				if q.Get("search_type") != "scan" || q.Has("offset") || q.Has("limit") {
					t.Error("unexpected scan parameters")
					http.Error(w, "unexpected query", http.StatusBadRequest)
					return
				}
				switch {
				case scope.item == "" && cursor == "":
					fmt.Fprintf(w, `{"seller_id":%s,"results":[],"paging":{"limit":50,"total":0}}`, scope.seller)
				case scope.item != "" && cursor == "":
					fmt.Fprintf(w, `{"seller_id":%s,"scroll_id":"next-%s","results":[%q],"paging":{"limit":50,"total":1}}`, scope.seller, scope.site, scope.item)
				case scope.item != "" && cursor == "next-"+scope.site:
					fmt.Fprintf(w, `{"seller_id":%s,"results":[],"paging":{"limit":50,"total":1}}`, scope.seller)
				default:
					t.Error("unexpected scan cursor")
					http.Error(w, "unexpected cursor", http.StatusBadRequest)
				}
				return
			}
			if scope.item != "" && r.URL.Path == "/marketplace/items/"+scope.item {
				tags := `[]`
				if scope.site == "MLB" {
					tags = `[null,123,{"unexpected":true}]`
				}
				fmt.Fprintf(w, `{"id":%q,"site_id":%q,"seller_id":%s,"user_logistic_type":"remote","title":"Synthetic item","status":"active","tags":%s}`, scope.item, scope.site, scope.seller, tags)
				return
			}
		}
		t.Errorf("unexpected platform path: %s", r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = &http.Client{Transport: server.Client().Transport, Timeout: 12 * time.Second}

	runID, err := s.StartListingInitialization(ctx, owner, store)
	if err != nil {
		t.Fatal(err)
	}
	// No client polling is necessary while the worker advances the durable
	// parent run: two nonempty scopes need four steps each; the empty scope
	// needs two. Allow a bounded extra step to avoid coupling to claim order.
	for step := 0; step < 11; step++ {
		if err := s.runListingTaskStep(ctx); err != nil {
			t.Fatalf("worker step %d: %v", step+1, err)
		}
	}
	status, err := s.GetListingInitializationStatus(ctx, owner, store)
	if err != nil || status.ID != runID || status.State != "completed" ||
		status.TotalScopes != 3 || status.CompletedScopes != 3 || status.Total == nil || *status.Total != 2 ||
		status.Discovered != 2 || status.Processed != 2 || status.Saved != 2 ||
		status.Partial != 0 || status.Skipped != 0 || status.ScopesChanged {
		t.Fatalf("unexpected completed parent status: %+v err=%v", status, err)
	}
	for _, item := range status.Items {
		want := 1
		if item.Site == "MLC" {
			want = 0
		}
		if item.RunID != runID || item.State != "completed" || !item.ScanComplete ||
			item.Total == nil || *item.Total != want || item.Saved != want {
			t.Fatalf("unexpected child completion: %+v", item)
		}
		page, err := s.ListPublished(ctx, owner, store, ListingScope{Site: item.Site, Logistic: item.Logistic}, 0)
		if err != nil || len(page.Items) != want || page.SyncedAt == nil {
			t.Fatalf("persisted site %s: items=%d want=%d synced=%v err=%v", item.Site, len(page.Items), want, page.SyncedAt, err)
		}
		if want == 1 {
			var tags string
			if err := db.QueryRow(ctx, `SELECT (details->'tags')::text FROM app.meli_published_listings
				WHERE store_id=$1::uuid AND site_id=$2 AND logistic_type=$3`, store, item.Site, item.Logistic).Scan(&tags); err != nil {
				t.Fatal(err)
			}
			wantTags := "[]"
			if item.Site == "MLB" {
				wantTags = `["dynamic_standard_price"]`
			}
			if tags != wantTags {
				t.Fatalf("full detail sync %s lost tag semantics: got %s want %s", item.Site, tags, wantTags)
			}
		}
	}
}

func TestListingContinuityPostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	s.cfg.ListingTasksEnabled = true
	s.cfg.ListingContinuityEnabled = true
	ctx := t.Context()
	if _, e := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour',marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]',marketplaces_status='verified' WHERE id=$1`, store); e != nil {
		t.Fatal(e)
	}
	tick := func() {
		if e := s.scheduleListingContinuity(ctx); e != nil {
			t.Fatal(e)
		}
	}
	tick()
	initial, e := s.GetListingInitializationStatus(ctx, owner, store)
	if e != nil || len(initial.Items) != 1 {
		t.Fatal(initial, e)
	}
	tick()
	if _, e = db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='completed',scan_complete=true,finished_at=now()-interval '25 hours' WHERE store_id=$1`, store); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details,checked_at)
        VALUES($1,'MLB','remote','MLB100','{"id":"MLB100","seller_id":987654,"title":"Keep"}',now()),
        ($1,'MLB','remote','MLB101','{"id":"MLB101","seller_id":987654,"partial":true}',now())`, store); e != nil {
		t.Fatal(e)
	}
	tick()
	calls := make(chan string, 6)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- r.URL.Path
		switch r.URL.Path {
		case "/marketplace/users/987654/items/search":
			if r.URL.Query().Get("scroll_id") == "cursor" {
				fmt.Fprint(w, `{"seller_id":987654,"results":[],"paging":{"total":3}}`)
				return
			}
			fmt.Fprint(w, `{"seller_id":987654,"results":["MLB100","MLB101","MLB102"],"scroll_id":"cursor","paging":{"total":3}}`)
		case "/marketplace/items/MLB102":
			fmt.Fprint(w, `{"id":"MLB102","seller_id":987654,"site_id":"MLB","user_logistic_type":"remote","title":"New"}`)
		case "/marketplace/items/MLB101":
			fmt.Fprint(w, `{"id":"MLB101","seller_id":987654,"site_id":"MLB","user_logistic_type":"remote","title":"New"}`)
		default:
			t.Error("refetched unchanged item", r.URL.Path)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	for step := 0; step < 5; step++ {
		tick()
		if e := s.runListingTaskStep(ctx); e != nil {
			t.Fatal(step, e)
		}
	}
	after, e := s.GetListingInitializationStatus(ctx, owner, store)
	if e != nil || after.ID != initial.ID || after.State != "completed" || after.Saved != 3 || len(calls) != 4 {
		t.Fatalf("continuity %+v calls %d err %v", after, len(calls), e)
	}
	page, e := s.ListPublished(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, 0)
	if e != nil || len(page.Items) != 3 {
		t.Fatalf("cached items %d %v", len(page.Items), e)
	}
	if _, e = db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=marketplaces||'[{"user_id":987655,"site_id":"MLM","logistic_type":"remote"}]'::jsonb WHERE id=$1`, store); e != nil {
		t.Fatal(e)
	}
	tick()
	expanded, e := s.GetListingInitializationStatus(ctx, owner, store)
	if e != nil || expanded.ID != initial.ID || expanded.TotalScopes != 2 || expanded.CompletedScopes != 1 || expanded.Saved != 3 || expanded.ScopesChanged {
		t.Fatalf("added site %+v %v", expanded, e)
	}
}

func TestListingBindingArchivePostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	s.cfg.ListingTasksEnabled = true
	ctx := context.Background()
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	bind := func(child string) {
		t.Helper()
		mapping := fmt.Sprintf(`[{"user_id":%s,"site_id":"MLB","logistic_type":"remote"}]`, child)
		if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=$2::jsonb,
			marketplaces_status='verified' WHERE id=$1`, store, mapping); err != nil {
			t.Fatal(err)
		}
	}
	save := func(child, up, title, updated string, partial bool, wantErr error) {
		t.Helper()
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		detail := listingDetail{ID: "MLB777", Site: scope.Site, Seller: json.Number(child),
			UserProduct: &up, Title: &title, LastUpdated: &updated, Partial: partial}
		if err := saveListingDetail(ctx, tx, store, scope, &detail); !errors.Is(err, wantErr) {
			t.Fatalf("save %s: got %v, want %v", title, err, wantErr)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	checkTitle := func(want string) {
		t.Helper()
		page, err := s.ListPublished(ctx, owner, store, scope, 0)
		var detail listingDetail
		if err != nil || len(page.Items) != 1 || json.Unmarshal(page.Items[0], &detail) != nil || detail.Title == nil || *detail.Title != want {
			t.Fatalf("wanted only %q, page=%+v err=%v", want, page, err)
		}
	}
	const original, replacement = "987654", "987659"
	const firstDate, newDate = "2025-02-01T12:00:00Z", "2025-02-02T12:00:00Z"
	bind(original)
	run, err := s.StartListingInitialization(ctx, owner, store)
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.claimListingTask(ctx)
	if err != nil || old.Seller != original {
		t.Fatalf("claim original: %+v %v", old, err)
	}
	oldBinding, _, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	save(original, "MLBU77", "Original", firstDate, false, nil)
	checkTitle("Original")

	bind(replacement)
	if _, err := s.claimListingTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("archived scope was claimable: %v", err)
	}
	if err := s.saveListingTaskItem(ctx, old, oldBinding, "MLB777", &listingDetail{ID: "MLB777"}, nil); !errors.Is(err, ErrListingAuthorizationChanged) {
		t.Fatalf("old authorization passed the checkpoint fence: %v", err)
	}
	if err := s.scheduleListingContinuity(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := s.claimListingTask(ctx)
	if err != nil || current.Seller != replacement || current.ID == old.ID {
		t.Fatalf("claim replacement: %+v %v", current, err)
	}
	save(replacement, "MLBU99", "Replacement", newDate, false, nil)
	checkTitle("Replacement")

	bind(original)
	if err := s.scheduleListingContinuity(ctx); err != nil {
		t.Fatal(err)
	}
	status, err := s.GetListingInitializationStatus(ctx, owner, store)
	if err != nil || status.ID != run || status.ScopesChanged || len(status.Items) != 1 || status.Items[0].ID != old.ID {
		t.Fatalf("old checkpoint not restored: %+v %v", status, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='completed',scan_complete=true,lease_token=NULL,lease_until=NULL,finished_at=now() WHERE id=$1`, old.ID); err != nil {
		t.Fatal(err)
	}
	if resumed, err := s.ResumeListingInitialization(ctx, owner, store); err != nil || resumed != run {
		t.Fatalf("late resume restarted completed scope: %s %v", resumed, err)
	}
	checkTitle("Original")
	save(original, "MLBU79", "Partial", newDate, true, errListingSnapshotNotApplied)
	save(original, "MLBU79", "Same timestamp", firstDate, false, errListingSnapshotNotApplied)
	checkTitle("Original")
	save(original, "MLBU79", "Verified reassignment", newDate, false, nil)
	save(original, "MLBU77", "Late original", firstDate, false, errListingSnapshotNotApplied)
	save(original, "", "Missing UP", "2025-02-03T12:00:00Z", false, errListingSnapshotNotApplied)
	checkTitle("Verified reassignment")
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), `DELETE FROM app.meli_listing_variant_archive WHERE store_id=$1`, store); err != nil {
			t.Error(err)
		}
	})
	var archived int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_variant_archive
		WHERE store_id=$1 AND seller_id=$2 AND details->>'user_product_id'='MLBU77'`, store, original).Scan(&archived); err != nil || archived != 1 {
		t.Fatalf("old variant snapshot count=%d err=%v", archived, err)
	}
}
