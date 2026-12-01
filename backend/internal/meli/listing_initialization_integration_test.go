package meli

import (
	"context"
	"testing"
	"time"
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
		if item.RunID != runID {
			t.Fatalf("global monitor lost parent run identity: got %q want %q", item.RunID, runID)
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
	if _, err := s.StartListingInitialization(ctx, owner, store); err != ErrListingAuthorizationChanged {
		t.Fatalf("must not reuse a parent run with stale site scopes: %v", err)
	}
	staleStatus, err := s.GetListingInitializationStatus(ctx, owner, store)
	if err != nil || staleStatus.ID != runID || !staleStatus.ScopesChanged || len(staleStatus.Items) != 3 {
		t.Fatalf("stale parent progress must remain visible with a scope-change marker: status=%+v err=%v", staleStatus, err)
	}
	var runCount int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_sync_runs WHERE store_id=$1::uuid`, store).Scan(&runCount); err != nil {
		t.Fatal(err)
	}
	if runCount != 1 {
		t.Fatalf("stale mapping must not create a second parent run before old tasks finish: runs=%d", runCount)
	}

	// Once old child tasks are terminal, the next explicit initialization may
	// replace those task rows using the newly verified child seller identity.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks
		SET state='failed',finished_at=clock_timestamp(),updated_at=clock_timestamp(),error_code='test'
		WHERE store_id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	remappedMarkets := `[
		{"user_id":987657,"site_id":"MLA","logistic_type":"remote"},
		{"user_id":987659,"site_id":"MLB","logistic_type":"remote"},
		{"user_id":987656,"site_id":"MLM","logistic_type":"cross_docking"}
	]`
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET marketplaces=$2::jsonb,marketplaces_status='verified' WHERE id=$1::uuid`, store, remappedMarkets); err != nil {
		t.Fatal(err)
	}
	newRunID, err := s.StartListingInitialization(ctx, owner, store)
	if err != nil || newRunID == "" || newRunID == runID {
		t.Fatalf("terminal tasks should be replaced after a verified child seller remap: old=%s new=%s err=%v", runID, newRunID, err)
	}
	newStatus, err := s.GetListingInitializationStatus(ctx, owner, store)
	if err != nil {
		t.Fatal(err)
	}
	if newStatus.ID != newRunID || newStatus.TotalScopes != 3 || len(newStatus.Items) != 3 || newStatus.ScopesChanged {
		t.Fatalf("new run did not use the remapped marketplace set: %+v", newStatus)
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
