package meli

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestOrderListingBackfillNotificationPostgres(t *testing.T) {
	var itemCalls atomic.Int32
	var limited atomic.Bool
	limited.Store(true)
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("backfill must be authorized read only")
			http.Error(w, "unexpected", 403)
			return
		}
		switch r.URL.Path {
		case "/marketplace/orders/10001", "/marketplace/orders/10002":
			id := strings.TrimPrefix(r.URL.Path, "/marketplace/orders/")
			raw := notifiedOrderFixture(id, "2026-11-21T01:00:00Z", "paid", "801")
			raw = strings.Replace(raw, `"order_items":[{"item":{"id":"MLB100","title":"Item"},"quantity":1,"unit_price":29.99,"currency_id":"USD"}]`, `"order_items":[{"item":{"id":"MLB100","title":"Cached"},"quantity":1,"unit_price":9.99,"currency_id":"USD"},{"item":{"id":"MLB101","title":"Missing"},"quantity":1,"unit_price":9.99,"currency_id":"USD"},{"item":{"id":"MLB101","title":"Missing variation","variation_id":123},"quantity":1,"unit_price":9.99,"currency_id":"USD"},{"item":{"id":"MLB102","title":"Missing second"},"quantity":1,"unit_price":9.99,"currency_id":"USD"},{"item":{"id":"MLM999","title":"Wrong site"},"quantity":1,"unit_price":9.99,"currency_id":"USD"}]`, 1)
			fmt.Fprint(w, raw)
		case "/marketplace/items/MLB101":
			itemCalls.Add(1)
			if r.URL.Query().Get("include_attributes") != "all" {
				t.Error("missing detail projection")
			}
			if limited.Load() {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(429)
				return
			}
			fmt.Fprint(w, `{"id":"MLB101","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","title":"Official item","cbt_item_id":"CBT123","user_product_id":"MLBU123","family_id":321}`)
		case "/marketplace/items/MLB102":
			itemCalls.Add(1)
			// Identity mismatch must never create a cache row.
			fmt.Fprint(w, `{"id":"MLB102","site_id":"MLB","seller_id":99999,"title":"Wrong seller"}`)
		default:
			// Existing dispatch SLA read may be unsupported for the synthetic shipment.
			http.NotFound(w, r)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := c.db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, args ...any) int { return c.count(t, query, args...) }
	exec(`INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
 VALUES($1,'MLB','remote','MLB100','{"id":"MLB100","seller_id":987654,"title":"Existing"}')`, c.store)
	apply := func(id string) {
		t.Helper()
		r, e := c.prepare(t, c.job("marketplace_orders", id, "987654"))
		if e != nil {
			t.Fatal(e)
		}
		if e = c.apply(t, r); e != nil {
			t.Fatal(e)
		}
	}
	apply("10001")
	apply("10001")
	apply("10002")
	if itemCalls.Load() != 0 || count("SELECT count(*) FROM app.meli_orders WHERE store_id=$1", c.store) != 2 {
		t.Fatal("order notification blocked on item GET")
	}
	if got := count("SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1", c.store); got != 2 {
		t.Fatalf("expected two exact missing item tasks, got %d", got)
	}
	if got := count("SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id IN ('MLB100','MLM999')", c.store); got != 0 {
		t.Fatal("cached/wrong-site item enqueued")
	}
	// Store pause leaves tasks durable but makes no provider request.
	exec("UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1", c.store)
	if worked, e := c.service.runOrderListingBackfillStep(ctx); e != nil || worked || itemCalls.Load() != 0 {
		t.Fatalf("paused store dispatched: %t %v", worked, e)
	}
	exec("UPDATE app.meli_store_connections SET operations_enabled=true,read_only_protection=true WHERE id=$1", c.store)
	// Force deterministic ordering across tasks, without changing retry policy.
	exec("UPDATE app.meli_order_listing_backfills SET next_due_at=now()-interval '10 seconds' WHERE store_id=$1 AND listing_id='MLB101'", c.store)
	step := func() {
		t.Helper()
		worked, e := c.service.runOrderListingBackfillStep(ctx)
		if e != nil || !worked {
			t.Fatalf("backfill step: %t %v", worked, e)
		}
	}
	step()
	if itemCalls.Load() != 1 || count("SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id='MLB101' AND state='retry_wait' AND failures=1 AND error_code='listing_rate_limited' AND next_due_at>now()", c.store) != 1 {
		t.Fatal("rate limit did not persist bounded retry")
	}
	if count("SELECT count(*) FROM app.meli_orders WHERE store_id=$1", c.store) != 2 {
		t.Fatal("item failure lost orders")
	}
	limited.Store(false)
	time.Sleep(1100 * time.Millisecond)
	exec("UPDATE app.meli_order_listing_backfills SET next_due_at=now()-interval '10 seconds' WHERE store_id=$1 AND listing_id='MLB101'", c.store)
	step()
	if count(`SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB101' AND details->>'cbt_item_id'='CBT123' AND details->>'user_product_id'='MLBU123'`, c.store) != 1 {
		t.Fatal("authorized item and platform mapping not stored")
	}
	step()
	if count("SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id='MLB102' AND state='failed' AND error_code='detail_identity_mismatch'", c.store) != 1 || count("SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB102'", c.store) != 0 {
		t.Fatal("contradictory seller detail accepted")
	}
	if count("SELECT count(*) FROM app.meli_listing_tasks WHERE store_id=$1", c.store) != 0 || count("SELECT count(*) FROM app.meli_listing_syncs WHERE store_id=$1", c.store) != 0 || count("SELECT count(*) FROM app.own_products WHERE owner_user_id=$1", c.owner) != 0 {
		t.Fatal("backfill changed full synchronization or product library")
	}
	apply("10002")
	if count("SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1", c.store) != 2 {
		t.Fatal("replay created new work")
	}
	// A concurrent full scan may fill the listing before the worker gets it.
	save := func(id string, item string) {
		t.Helper()
		e := pgx.BeginFunc(ctx, c.db, func(tx pgx.Tx) error {
			var ignored string
			if err := tx.QueryRow(ctx, "SELECT id::text FROM app.meli_store_connections WHERE id=$1 FOR SHARE", c.store).Scan(&ignored); err != nil {
				return err
			}
			return upsertOrderRecord(ctx, tx, c.store, OrderScope{Site: "MLB", Logistic: "remote"}, "987654", OrderRecord{ID: id, Status: "paid", CurrencyID: "USD", TotalAmount: "10", DateCreated: time.Now().UTC(), LastUpdated: time.Now().UTC(), Items: []OrderLine{{ItemID: item, Title: "Item", Quantity: 1, UnitPrice: "10", CurrencyID: "USD"}}})
		})
		if e != nil {
			t.Fatal(e)
		}
	}
	save("10003", "MLB103")
	exec(`INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details) VALUES($1,'MLB','remote','MLB103','{"seller_id":987654,"title":"Concurrent"}')`, c.store)
	before := itemCalls.Load()
	step()
	if itemCalls.Load() != before || count("SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB103' AND details->>'title'='Concurrent'", c.store) != 1 {
		t.Fatal("concurrent cache was overwritten or re-read")
	}
	save("10004", "MLB104")
	exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987655,"site_id":"MLB","logistic_type":"remote"}]' WHERE id=$1`, c.store)
	if worked, err := c.service.runOrderListingBackfillStep(ctx); err != nil || worked {
		t.Fatalf("revoked mapping must stay dormant: worked=%v err=%v", worked, err)
	}
	if itemCalls.Load() != before || count("SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id='MLB104' AND state='queued'", c.store) != 1 {
		t.Fatal("revoked mapping lost its checkpoint or dispatched")
	}
}

func TestOrderListingBackfillAuthorizationBoundariesPostgres(t *testing.T) {
	var itemCalls atomic.Int32
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		itemCalls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_reauthorized_access" || r.URL.Path != "/marketplace/items/MLB202" {
			t.Error("unexpected item dispatch")
			http.Error(w, "unexpected", 403)
			return
		}
		fmt.Fprint(w, `{"id":"MLB202","site_id":"MLB","seller_id":987654,"title":"No logistic evidence"}`)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := c.db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	enqueue := func(item string) {
		t.Helper()
		err := pgx.BeginFunc(ctx, c.db, func(tx pgx.Tx) error {
			return enqueueOrderListingBackfills(ctx, tx, c.store, OrderScope{Site: "MLB", Logistic: "remote"}, "987654", OrderRecord{Items: []OrderLine{{ItemID: item}}})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	enqueue("MLB201")
	claim, err := c.service.claimOrderListingBackfill(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Reproduce the precise interleaving: authorization A is returned, then a
	// same-parent/child reauthorization replaces its ciphertext before row B.
	authA, _, err := c.service.RequireSiteConnection(ctx, c.owner, c.store, "MLB", "remote")
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := c.service.cipher.Seal("synthetic_reauthorized_access", tokenAAD(c.owner, c.parent, "access"))
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE app.meli_store_connections SET access_token_ciphertext=$2, access_token_expires_at=now()+interval '2 hours' WHERE id=$1`, c.store, replacement)
	rowB, _, err := c.service.listingScope(ctx, c.owner, c.store, claim.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.service.runAuthorizedOrderListingBackfill(ctx, ctx, claim, rowB, authA); err != nil {
		t.Fatal(err)
	}
	if itemCalls.Load() != 0 || c.count(t, `SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id='MLB201' AND state='retry_wait' AND error_code='authorization_changed' AND failures=0`, c.store) != 1 || c.count(t, `SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB201'`, c.store) != 0 {
		t.Fatal("stale authorization dispatched, persisted, or consumed the retry budget")
	}
	exec(`UPDATE app.meli_order_listing_backfills SET next_due_at=now()+interval '1 hour' WHERE store_id=$1 AND listing_id='MLB201'`, c.store)
	// Identical site+child can legitimately have two different logistics scopes.
	// A detail response without the discriminator cannot prove either one.
	exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987654,"site_id":"MLB","logistic_type":"fulfillment"}]' WHERE id=$1`, c.store)
	enqueue("MLB202")
	worked, err := c.service.runOrderListingBackfillStep(ctx)
	if err != nil || !worked {
		t.Fatalf("ambiguous step: %t %v", worked, err)
	}
	if itemCalls.Load() != 1 || c.count(t, `SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id='MLB202' AND state='failed' AND error_code='detail_logistic_unverified'`, c.store) != 1 || c.count(t, `SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB202'`, c.store) != 0 {
		t.Fatal("ambiguous logistics response persisted")
	}
}

func TestOrderListingBackfillAuthRecoveryPostgres(t *testing.T) {
	var calls atomic.Int32
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/items/MLB301" || r.Header.Get("Authorization") != "Bearer synthetic_reauthorized_access" {
			t.Error("unexpected request")
			http.Error(w, "unexpected", 403)
			return
		}
		fmt.Fprint(w, `{"id":"MLB301","site_id":"MLB","seller_id":987654,"title":"Recovered item"}`)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := c.db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	save := func(order, item string, created time.Time) {
		t.Helper()
		err := pgx.BeginFunc(ctx, c.db, func(tx pgx.Tx) error {
			var locked string
			if e := tx.QueryRow(ctx, "SELECT id::text FROM app.meli_store_connections WHERE id=$1 FOR SHARE", c.store).Scan(&locked); e != nil {
				return e
			}
			return upsertOrderRecord(ctx, tx, c.store, OrderScope{Site: "MLB", Logistic: "remote"}, "987654", OrderRecord{ID: order, Status: "paid", CurrencyID: "USD", TotalAmount: "10", DateCreated: created, LastUpdated: time.Now().UTC(), Items: []OrderLine{{ItemID: item, Title: "Item", Quantity: 1, UnitPrice: "10", CurrencyID: "USD"}}})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().UTC().Add(-time.Minute)
	save("10101", "MLB301", old)
	save("10102", "MLB302", old)
	exec(`UPDATE app.meli_order_listing_backfills SET state='failed',error_code='detail_identity_mismatch',finished_at=clock_timestamp() WHERE store_id=$1 AND listing_id='MLB302'`, c.store)
	exec(`UPDATE app.meli_store_connections SET status='reauth_required' WHERE id=$1`, c.store)
	worked, err := c.service.runOrderListingBackfillStep(ctx)
	if err != nil || !worked {
		t.Fatalf("failed auth step: %t %v", worked, err)
	}
	count := func(q string) int { return c.count(t, q, c.store) }
	if calls.Load() != 0 || count(`SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id='MLB301' AND state='failed' AND error_code='reauthorization_required'`) != 1 {
		t.Fatal("authorization failure not classified")
	}
	time.Sleep(10 * time.Millisecond)
	save("10103", "MLB301", time.Now().UTC())
	if count(`SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND state='failed'`) != 2 {
		t.Fatal("invalid authorization reopened")
	}
	replacement, err := c.service.cipher.Seal("synthetic_reauthorized_access", tokenAAD(c.owner, c.parent, "access"))
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE app.meli_store_connections SET status='connected',access_token_ciphertext=$2,access_token_expires_at=clock_timestamp()+interval '2 hours',updated_at=clock_timestamp() WHERE id=$1`, c.store, replacement)
	save("10101", "MLB301", old)
	if count(`SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND state='failed'`) != 2 {
		t.Fatal("old order update reopened")
	}
	fresh := time.Now().UTC()
	save("10104", "MLB301", fresh)
	save("10104", "MLB301", fresh)
	save("10105", "MLB302", fresh)
	if count(`SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1`) != 2 || count(`SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id='MLB301' AND state='queued' AND failures=0`) != 1 || count(`SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id='MLB302' AND state='failed' AND error_code='detail_identity_mismatch'`) != 1 {
		t.Fatal("new order recovery or permanent failure fence incorrect")
	}
	worked, err = c.service.runOrderListingBackfillStep(ctx)
	if err != nil || !worked {
		t.Fatalf("recovered step: %t %v", worked, err)
	}
	save("10104", "MLB301", fresh)
	if calls.Load() != 1 || count(`SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB301'`) != 1 || count(`SELECT count(*) FROM app.meli_order_listing_backfills WHERE store_id=$1 AND listing_id='MLB301' AND state='completed'`) != 1 {
		t.Fatal("recovered task did not complete exactly once")
	}
}
