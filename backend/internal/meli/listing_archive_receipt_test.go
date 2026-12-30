package meli

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestListingRejectedSnapshotOutcomesPostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := context.Background()
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]'::jsonb,marketplaces_status='verified' WHERE id=$1`, store); err != nil {
		t.Fatal(err)
	}
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	const key = "MLB777"
	const when = "2026-01-01T00:00:00Z"
	first, second, at := "MLBU11", "MLBU12", when
	detail := listingDetail{ID: key, Site: scope.Site, Seller: json.Number(seller), UserProduct: &first, LastUpdated: &at}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = saveListingDetail(ctx, tx, store, scope, &detail); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	detail.UserProduct = &second // equal time + different identity: trigger suppresses this row.
	task, err := insertListingTaskFixture(ctx, s, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id) VALUES($1,$2)`, task, key); err != nil {
		t.Fatal(err)
	}
	c, err := s.claimListingTask(ctx)
	if err != nil || c.ID != task {
		t.Fatalf("claim %v %v", c.ID, err)
	}
	if result, err := s.saveListingTaskItemResult(ctx, c, row, key, &detail, nil); err != nil || result != "snapshot_rejected" {
		t.Fatalf("worker receipt %s: %v", result, err)
	}
	var state, code string
	if err = db.QueryRow(ctx, `SELECT state,error_code FROM app.meli_listing_task_items WHERE task_id=$1 AND listing_id=$2`, task, key).Scan(&state, &code); err != nil || state != "skipped" || code != "snapshot_rejected" {
		t.Fatalf("task item %q/%q: %v", state, code, err)
	}
	// Ordinary skips still count as skipped, but do not impersonate rejected
	// snapshots in either status readback.
	if _, err = db.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id,state) VALUES($1,'MLB778','skipped')`, task); err != nil {
		t.Fatal(err)
	}
	status, err := s.getListingTaskStatus(ctx, owner, store, scope)
	if err != nil || status.Skipped != 2 || status.SnapshotRejected != 1 {
		t.Fatalf("snapshot counters %+v %v", status, err)
	}
	rows, err := s.ListListingTaskStatuses(ctx, owner)
	if err != nil || len(rows) != 1 || rows[0].SnapshotRejected != 1 {
		t.Fatalf("monitor %+v %v", rows, err)
	}
	if _, err = db.Exec(ctx, `UPDATE app.meli_listing_task_items SET error_code='arbitrary string' WHERE task_id=$1 AND listing_id=$2`, task, key); err == nil {
		t.Fatal("unexpected snapshot reason accepted")
	}
	var b orderListingBackfillClaim
	now := time.Now().UTC()
	b.RefreshAfter = &now
	b.Owner = owner
	b.Store = store
	b.ParentSeller = row.sellerID
	b.Seller = seller
	b.Scope = scope
	b.ItemID = key
	if err = db.QueryRow(ctx, `INSERT INTO app.meli_order_listing_backfills(store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id,listing_id,refresh_after,state,lease_token,lease_until)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,'running',gen_random_uuid(),clock_timestamp()+interval '1 minute') RETURNING id::text,lease_token::text`, store, owner, row.sellerID, scope.Site, scope.Logistic, seller, key, now).Scan(&b.ID, &b.LeaseToken); err != nil {
		t.Fatal(err)
	}
	if err = s.persistOrderListingBackfill(ctx, b, row, &detail); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, `SELECT state,error_code FROM app.meli_order_listing_backfills WHERE id=$1`, b.ID).Scan(&state, &code); err != nil || state != "failed" || code != "listing_snapshot_not_applied" {
		t.Fatalf("backfill %s %s: %v", state, code, err)
	}
	c, err = s.claimListingTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.releaseListingTaskBeforeSend(ctx, c, "authorization_changed"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.claimListingTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("immediately reclaimed authorization fence: %v", err)
	}
}
func TestListingArchiveSchemaPreflightPostgres(t *testing.T) {
	s, db, _, _ := setupRefreshTest(t)
	ctx := context.Background()
	if err := s.CheckListingTaskSchema(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`ALTER TABLE app.meli_published_listings DISABLE TRIGGER meli_listing_variant_archive`, `ALTER TABLE app.meli_listing_syncs DROP CONSTRAINT meli_listing_syncs_pkey`, `ALTER TABLE app.meli_listing_variant_archive DISABLE ROW LEVEL SECURITY`} {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
		if err = checkListingTaskSchema(ctx, tx); err == nil {
			t.Fatalf("incomplete migration passed: %s", q)
		}
		if err = tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var public bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_class t, LATERAL aclexplode(coalesce(t.relacl,acldefault('r',t.relowner))) g WHERE t.relnamespace='app'::regnamespace AND t.relname=ANY(ARRAY['meli_listing_variant_archive','size_chart_uploads','meli_listing_actions']) AND g.grantee=0)`).Scan(&public); err != nil || public {
		t.Fatalf("unexpected PUBLIC table access %v %v", public, err)
	}
}
