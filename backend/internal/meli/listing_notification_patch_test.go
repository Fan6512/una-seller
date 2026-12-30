package meli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
)

func TestListingNotificationPatchPostgres(t *testing.T) {
	var response atomic.Value
	response.Store(`{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"paused","sub_status":[],"price":999,"available_quantity":0,"last_updated":"2026-11-22T00:00:00Z"}`)
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/items/MLB123" {
			t.Error("unexpected request")
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, response.Load().(string))
	})
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := c.db.Exec(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	exec(`INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details) VALUES($1,'MLB','remote','MLB123','{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"active","sub_status":["under_review"],"available_quantity":8,"price":12,"pictures":[{"id":"keep"}],"last_updated":"2026-11-21T00:00:00Z"}')`, c.store)
	exec(`INSERT INTO app.meli_item_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,item_id,status,last_updated,checked_at) VALUES($1,$2,$3,'987654','MLB','MLB123','closed','2026-11-22T00:00:00Z',now())`, c.store, c.owner, c.parent)
	read := func() map[string]any {
		t.Helper()
		page, err := c.service.ListPublished(t.Context(), c.owner, c.store, scope, 0)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("read: %+v %v", page, err)
		}
		var got map[string]any
		if err = json.Unmarshal(page.Items[0], &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if read()["status"] != "active" {
		t.Fatal("historical notice without patch altered cache")
	}
	job := c.job("marketplace_items", "MLB123", "987654")
	apply := func() {
		t.Helper()
		r, err := c.prepare(t, job)
		if err != nil {
			t.Fatal(err)
		}
		if err = c.apply(t, r); err != nil {
			t.Fatal(err)
		}
	}
	apply()
	apply()
	got := read()
	if got["status"] != "paused" || got["available_quantity"] != float64(0) || got["price"] != float64(12) || len(got["sub_status"].([]any)) != 0 || len(got["pictures"].([]any)) != 1 {
		t.Fatalf("wrong overlay: %+v", got)
	}
	// A read paused or reauthorized between its first snapshot and SELECT
	// must return local full-cache fields, not the now-ineligible overlay.
	row, seller, err := c.service.listingScope(t.Context(), c.owner, c.store, scope)
	if err != nil {
		t.Fatal(err)
	}
	staleRead := func() {
		t.Helper()
		page, err := c.service.listPublishedFromSnapshot(t.Context(), c.owner, c.store, scope, 0, row, seller)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("stale read: %+v %v", page, err)
		}
		var x map[string]any
		if json.Unmarshal(page.Items[0], &x) != nil || x["status"] != "active" {
			t.Fatal("stale snapshot overlaid")
		}
	}
	exec(`UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1`, c.store)
	staleRead()
	if read()["status"] != "active" {
		t.Fatal("paused local cache not readable")
	}
	replacement, err := c.service.cipher.Seal("synthetic_new_access", tokenAAD(c.owner, c.parent, "access"))
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE app.meli_store_connections SET operations_enabled=true,access_token_ciphertext=$2 WHERE id=$1`, c.store, replacement)
	staleRead()
	if read()["status"] != "paused" {
		t.Fatal("current authorized read lost patch")
	}
	// Prepare an ambiguous event under a different mapping; restoring the
	// original mapping and token before Apply cannot authorize clearing.
	exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987654,"site_id":"MLB","logistic_type":"fulfillment"}]' WHERE id=$1`, c.store)
	response.Store(`{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"closed","last_updated":"2026-11-24T00:00:00Z"}`)
	staleEvent, err := c.prepare(t, job)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE app.meli_store_connections SET marketplaces=$2::jsonb,access_token_ciphertext=$3 WHERE id=$1`, c.store, string(row.marketsJSON), row.accessCipher)
	if err = c.apply(t, staleEvent); !errors.Is(err, notifications.ErrScope) {
		t.Fatalf("old ambiguous event applied: %v", err)
	}
	if read()["status"] != "paused" {
		t.Fatal("old ambiguous event cleared current patch")
	}
	response.Store(`{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"closed","last_updated":"2099-01-01T00:00:00Z"}`)
	if _, err = c.prepare(t, job); !errors.Is(err, ErrOrderInvalidResponse) {
		t.Fatalf("future notice accepted: %v", err)
	}
	if read()["status"] != "paused" {
		t.Fatal("future event changed projection")
	}
	response.Store(`{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"closed","last_updated":"2026-11-23T00:00:00Z"}`)
	apply()
	response.Store(`{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"active","available_quantity":99,"last_updated":"2026-11-21T00:00:00Z"}`)
	apply()
	got = read()
	if got["status"] != "closed" || got["available_quantity"] != float64(0) {
		t.Fatalf("stale or missing field regressed: %+v", got)
	}
	if c.count(t, `SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1 AND details->>'status'='active' AND details->>'available_quantity'='8'`, c.store) != 1 || c.count(t, `SELECT count(*) FROM app.meli_listing_syncs WHERE store_id=$1`, c.store) != 0 {
		t.Fatal("notification mutated authoritative cache or full sync")
	}
	exec(`UPDATE app.meli_published_listings SET details=jsonb_set(details,'{last_updated}','"2026-11-24T00:00:00Z"') WHERE store_id=$1`, c.store)
	if read()["status"] != "active" || read()["available_quantity"] != float64(8) {
		t.Fatal("newer authoritative cache did not win")
	}
	exec(`UPDATE app.meli_published_listings SET details=jsonb_set(details,'{last_updated}','"2026-11-21T00:00:00Z"') WHERE store_id=$1`, c.store)
	exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987654,"site_id":"MLB","logistic_type":"fulfillment"}]' WHERE id=$1`, c.store)
	if read()["status"] != "active" {
		t.Fatal("ambiguous logistics overlaid")
	}
	response.Store(`{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"paused","last_updated":"2026-11-25T00:00:00Z"}`)
	apply()
	if read()["status"] != "active" {
		t.Fatal("ambiguous notification overlaid")
	}
	exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]' WHERE id=$1`, c.store)
	if read()["status"] != "active" {
		t.Fatal("ambiguous evidence survived mapping restoration")
	}
	if _, err := c.service.ListPublished(t.Context(), c.store, c.store, scope, 0); err == nil {
		t.Fatal("cross-owner list succeeded")
	}
	r, err := c.prepare(t, job)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1`, c.store)
	if err = c.apply(t, r); !errors.Is(err, notifications.ErrScope) {
		t.Fatalf("revoked apply: %v", err)
	}
	if _, err = c.service.ListPublished(t.Context(), c.owner, c.store, scope, 0); err == nil {
		t.Fatal("revoked store readable")
	}
}

func TestListingNotificationRefreshPostgres(t *testing.T) {
	var updated atomic.Value
	updated.Store("2026-11-22T00:00:00Z")
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/marketplace/items/MLB123" {
			t.Error("unexpected request")
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"id":"MLB123","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","status":"active","price":99,"available_quantity":4,"title":"Fresh","last_updated":%q}`, updated.Load())
	})
	c.service.cfg.ListingTasksEnabled = true
	c.service.cfg.ListingContinuityEnabled = true
	ctx := t.Context()
	notify := func() {
		event, e := c.prepare(t, c.job("marketplace_items", "MLB123", "987654"))
		if e != nil {
			t.Fatal(e)
		}
		if e = c.apply(t, event); e != nil {
			t.Fatal(e)
		}
	}
	notify()
	old, err := c.service.claimOrderListingBackfill(ctx)
	if err != nil {
		t.Fatal(err)
	}
	updated.Store("2026-11-23T00:00:00Z")
	notify()
	if e := c.service.finishOrderListingBackfill(ctx, old, "completed", "", 0, false); !errors.Is(e, errListingTaskLease) {
		t.Fatal("stale lease", e)
	}
	work := func() {
		if ok, e := c.service.runOrderListingBackfillStep(ctx); !ok || e != nil {
			t.Fatal("refresh", ok, e)
		}
		if c.count(t, `SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB123' AND details->>'price'='99' AND details->>'available_quantity'='4' AND details->>'title'='Fresh'`, c.store) != 1 {
			t.Fatal("missing verified detail")
		}
	}
	work()
	notify()
	if ok, e := c.service.runOrderListingBackfillStep(ctx); ok || e != nil {
		t.Fatal("duplicate notification fetched again", e)
	}
	if _, e := c.db.Exec(ctx, `UPDATE app.meli_published_listings SET details=jsonb_set(details,'{price}','1') WHERE store_id=$1`, c.store); e != nil {
		t.Fatal(e)
	}
	updated.Store("2026-11-24T00:00:00Z")
	notify()
	work()
	tx, err := c.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	older := "2026-11-20T00:00:00Z"
	stale := listingDetail{ID: "MLB123", Seller: "987654", Site: "MLB", Logistic: "remote", LastUpdated: &older}
	if err = saveListingDetail(ctx, tx, c.store, ListingScope{Site: "MLB", Logistic: "remote"}, &stale); !errors.Is(err, errListingSnapshotNotApplied) {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if c.count(t, `SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB123' AND details->>'price'='99'`, c.store) != 1 {
		t.Fatal("late snapshot overwrote newer price")
	}
}
