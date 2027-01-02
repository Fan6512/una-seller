package meli

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestOrderPurchaseManualLinkAndSellerIsolation(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	_, err := db.Exec(ctx, `INSERT INTO app.meli_orders
 (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated)
 VALUES($1::uuid,'MLB','remote','987654','401','paid','USD',12.34,now(),now())`, store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveOrderPurchaseWithShipping(ctx, owner, store, scope, "401", "", "10", "", "SF001", nil); !errors.Is(err, ErrTrackingUnavailable) {
		t.Fatal("tracking requires a single line and schema", err)
	}
	missing, err := s.GetOrderPurchase(ctx, owner, store, scope, "401")
	if err != nil || missing != nil {
		t.Fatalf("new order purchase=%+v error=%v", missing, err)
	}
	// A distinct unlinked order proves the filter is applied before pagination.
	if _, err = db.Exec(ctx, `INSERT INTO app.meli_orders
 (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated)
 VALUES($1::uuid,'MLB','remote','987654','402','paid','USD',9.99,now(),now())`, store); err != nil {
		t.Fatal(err)
	}
	const purchaseID = "1234567890123456"
	if _, err := s.SetStoreOperationPreference(ctx, owner, store, "read_only", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveOrderPurchase(ctx, owner, store, scope, "401", purchaseID, "16.00", nil); !errors.Is(err, ErrStoreReadOnly) {
		t.Fatal("protected purchase edited", err)
	}
	if got, err := s.GetOrderPurchase(ctx, owner, store, scope, "401"); err != nil || got != nil {
		t.Fatal("protected purchase history", got, err)
	}
	if _, err := s.SetStoreOperationPreference(ctx, owner, store, "read_only", false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveOrderPurchase(ctx, owner, store, scope, "401", purchaseID, "16.00", nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetOrderPurchase(ctx, owner, store, scope, "401")
	if err != nil || got == nil || got.PurchaseOrderID != purchaseID || got.CostCNY == nil || *got.CostCNY != "16" || got.Source != "manual" {
		t.Fatalf("purchase=%+v error=%v", got, err)
	}
	linked, err := s.ListOrders(ctx, owner, store, scope, "", "linked", 0)
	if err != nil || len(linked.Items) != 1 || linked.Items[0].PurchaseOrderID != purchaseID ||
		linked.Items[0].PurchaseCostCNY == nil || *linked.Items[0].PurchaseCostCNY != "16" {
		t.Fatalf("linked purchase filter returned %+v, %v", linked, err)
	}
	unlinked, err := s.ListOrders(ctx, owner, store, scope, "", "unlinked", 0)
	if err != nil || len(unlinked.Items) != 1 || unlinked.Items[0].ID != "402" ||
		unlinked.Items[0].PurchaseOrderID != "" || unlinked.Items[0].PurchaseCostCNY != nil {
		t.Fatalf("unlinked purchase filter returned %+v, %v", unlinked, err)
	}
	for _, tc := range []struct{ state, id string }{
		{"business_purchased", "401"}, {"business_unpurchased", "402"},
	} {
		page, err := s.ListOrders(ctx, owner, store, scope, tc.state, "", 0)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != tc.id {
			t.Fatalf("business filter %s: %+v %v", tc.state, page, err)
		}
		search, err := s.SearchOrders(ctx, owner, OrderSearchFilter{Store: store, Site: "MLB", Logistic: "remote", Status: tc.state})
		if err != nil || len(search.Items) != 1 || search.Items[0].ID != tc.id {
			t.Fatalf("business search %s: %+v %v", tc.state, search, err)
		}
	}
	// Both refunds are one business bucket; the raw transaction remains intact.
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET status=CASE WHEN order_id='401' THEN 'partially_refunded' ELSE 'refunded' END
 WHERE store_id=$1 AND order_id IN ('401','402')`, store); err != nil {
		t.Fatal(err)
	}
	refunded, err := s.ListOrders(ctx, owner, store, scope, "business_refunded", "", 0)
	if err != nil || len(refunded.Items) != 2 {
		t.Fatalf("full/partial refund filter: %+v %v", refunded, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET status='paid' WHERE store_id=$1 AND order_id IN ('401','402')`, store); err != nil {
		t.Fatal(err)
	}
	// Logistics exceptions are a distinct business bucket, not transaction
	// cancellation. List and search must derive the same business state.
	for _, tc := range []struct {
		snapshot, state string
		issue           bool
	}{
		{`{"shipment_id":"991","status":"not_delivered"}`, "business_logistics_exception", true},
		{`{"shipment_id":"991","status":"cancelled","shipped_at":"2026-11-20T00:00:00Z"}`, "business_logistics_exception", true},
		{`{"shipment_id":"991","status":"cancelled"}`, "business_logistics_exception", true},
		{`{"shipment_id":"991","status":"shipped","substatus":"bad_address"}`, "business_logistics_exception", true},
		{`{"shipment_id":"991","status":"shipped","substatus":"in_transit"}`, "business_shipped", false},
		{`{"shipment_id":"991","status":"delivered"}`, "business_delivered", false},
		{`{"shipment_id":"992","status":"not_delivered"}`, "business_purchased", false},
	} {
		if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET shipment_id='991',shipment_snapshot=$2::jsonb
 WHERE store_id=$1 AND order_id='401'`, store, tc.snapshot); err != nil {
			t.Fatal(err)
		}
		page, err := s.ListOrders(ctx, owner, store, scope, tc.state, "", 0)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != "401" {
			t.Fatalf("exception list %s: %+v %v", tc.state, page, err)
		}
		search, err := s.SearchOrders(ctx, owner, OrderSearchFilter{Store: store, Site: "MLB", Logistic: "remote", Status: tc.state})
		if err != nil || len(search.Items) != 1 || search.Items[0].ID != "401" {
			t.Fatalf("exception search %s: %+v %v", tc.state, search, err)
		}
		issues, err := s.ListOrders(ctx, owner, store, scope, "business_logistics_exception", "", 0)
		if err != nil || (len(issues.Items) == 1) != tc.issue {
			t.Fatalf("exception bucket: %+v %v", issues, err)
		}
		if tc.issue {
			for _, state := range []string{"business_shipped", "business_purchased"} {
				normal, err := s.ListOrders(ctx, owner, store, scope, state, "", 0)
				if err != nil || len(normal.Items) != 0 {
					t.Fatalf("exception leaked into %s: %+v %v", state, normal, err)
				}
			}
		}
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET status='cancelled',shipment_snapshot='{"shipment_id":"991","status":"not_delivered"}'::jsonb
 WHERE store_id=$1 AND order_id='401'`, store); err != nil {
		t.Fatal(err)
	}
	cancelled, err := s.ListOrders(ctx, owner, store, scope, "business_cancelled", "", 0)
	if err != nil || len(cancelled.Items) != 1 || cancelled.Items[0].ID != "401" {
		t.Fatalf("cancelled business filter: %+v %v", cancelled, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET status='paid' WHERE store_id=$1 AND order_id='401'`, store); err != nil {
		t.Fatal(err)
	}
	detail, err := s.GetOrder(ctx, owner, store, scope, "401")
	if err != nil || detail.PurchaseOrderID != purchaseID {
		t.Fatalf("order purchase detail missing: %+v, %v", detail, err)
	}
	for _, version := range []*time.Time{nil, &got.UpdatedAt} {
		replayed, err := s.SaveOrderPurchase(ctx, owner, store, scope, "401", purchaseID, "16.0", version)
		if err != nil || !replayed.UpdatedAt.Equal(got.UpdatedAt) {
			t.Fatalf("replay changed purchase version: %+v, %v", replayed, err)
		}
	}
	type saveResult struct {
		purchase *OrderPurchase
		err      error
	}
	results := make(chan saveResult, 2)
	for _, cost := range []string{"17", "18"} {
		go func() {
			purchase, err := s.SaveOrderPurchase(ctx, owner, store, scope, "401", purchaseID, cost, &got.UpdatedAt)
			results <- saveResult{purchase, err}
		}()
	}
	var winner *OrderPurchase
	conflicts := 0
	for range 2 {
		result := <-results
		switch {
		case result.err == nil:
			winner = result.purchase
		case errors.Is(result.err, ErrOrderPurchaseConflict):
			conflicts++
		default:
			t.Fatal(result.err)
		}
	}
	latest, err := s.GetOrderPurchase(ctx, owner, store, scope, "401")
	if err != nil || latest == nil || conflicts != 1 || winner == nil || !winner.UpdatedAt.After(got.UpdatedAt) ||
		!latest.UpdatedAt.Equal(winner.UpdatedAt) || *latest.CostCNY != *winner.CostCNY {
		t.Fatalf("purchase after concurrent writes: latest=%+v winner=%+v conflicts=%d error=%v", latest, winner, conflicts, err)
	}
	if _, err = s.SaveOrderPurchase(ctx, owner, store, scope, "401", purchaseID, "16.123", nil); !errors.Is(err, ErrOrderPurchaseInvalid) {
		t.Fatalf("invalid cost accepted: %v", err)
	}
	if _, err = s.SaveOrderPurchase(ctx, owner, store, scope, "401", "bad-number", "", nil); !errors.Is(err, ErrOrderPurchaseInvalid) {
		t.Fatalf("invalid purchase ID accepted: %v", err)
	}
	if _, err = s.SaveOrderPurchase(ctx, "550e8400-e29b-41d4-a716-446655440000", store, scope, "401", purchaseID, "99", nil); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("cross owner write: %v", err)
	}
	var otherStore string
	err = db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status,marketplaces,marketplaces_status)
 SELECT owner_user_id,seller_id||'0','reauth_required',marketplaces,'verified'
 FROM app.meli_store_connections WHERE id=$1::uuid RETURNING id::text`, store).Scan(&otherStore)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec(ctx, "DELETE FROM app.meli_store_connections WHERE id=$1::uuid", otherStore)
	checkIsolation := func(storeID string, scope OrderScope) {
		t.Helper()
		if _, err := s.GetOrderPurchase(ctx, owner, storeID, scope, "401"); !errors.Is(err, ErrOrderNotFound) {
			t.Fatalf("purchase read for %s %+v: %v", storeID, scope, err)
		}
		if _, err := s.SaveOrderPurchase(ctx, owner, storeID, scope, "401", purchaseID, "99", &winner.UpdatedAt); !errors.Is(err, ErrOrderNotFound) {
			t.Fatalf("purchase write for %s %+v: %v", storeID, scope, err)
		}
	}
	checkIsolation(otherStore, scope)
	checkIsolation(store, OrderScope{Site: "MLA", Logistic: "remote"})
	checkIsolation(store, OrderScope{Site: "MLB", Logistic: "fulfillment"})
	_, err = db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=
 '[{"user_id":987655,"site_id":"MLB","logistic_type":"remote"}]'::jsonb WHERE id=$1::uuid`, store)
	if err != nil {
		t.Fatal(err)
	}
	checkIsolation(store, scope)
	if _, err = db.Exec(ctx, `INSERT INTO app.meli_orders
 (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated)
 VALUES($1::uuid,'MLB','remote','987655','401','paid','USD',12.34,now(),now())`, store); err != nil {
		t.Fatal(err)
	}
	remapped, err := s.GetOrderPurchase(ctx, owner, store, scope, "401")
	if err != nil || remapped != nil {
		t.Fatalf("previous seller purchase leaked after remapping: %+v, %v", remapped, err)
	}
	newSellerOrder, err := s.GetOrder(ctx, owner, store, scope, "401")
	if err != nil || newSellerOrder.PurchaseOrderID != "" || newSellerOrder.PurchaseCostCNY != nil {
		t.Fatalf("remapped seller can see previous purchase: %+v, %v", newSellerOrder, err)
	}
	remappedLinked, err := s.ListOrders(ctx, owner, store, scope, "", "linked", 0)
	if err != nil || len(remappedLinked.Items) != 0 {
		t.Fatalf("remapped seller linked results: %+v, %v", remappedLinked, err)
	}
	if _, err = s.SaveOrderPurchase(ctx, owner, store, scope, "401", purchaseID, "99", &winner.UpdatedAt); !errors.Is(err, ErrOrderPurchaseConflict) {
		t.Fatalf("previous seller version accepted after remapping: %v", err)
	}
}

func TestManualTrackingPurchasePG17(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	_, err := db.Exec(ctx, `INSERT INTO app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,order_items)
 VALUES($1::uuid,'MLB','remote','987654','555','paid','USD',12.34,now(),now(),'[{"item_id":"MLB1","quantity":2}]')`, store)
	if err != nil {
		t.Fatal(err)
	}
	if !s.TrackingPurchaseEnabled(ctx, owner, store, scope, "555") {
		t.Fatal("missing capability")
	}
	save := func() (*OrderPurchase, error) {
		return s.SaveOrderPurchaseWithShipping(ctx, owner, store, scope, "555", "", "39.00", "", "SF123", nil)
	}
	first, e := save()
	if e != nil {
		t.Fatal(e)
	}
	again, e := save()
	if e != nil || !again.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatal("duplicate", e)
	}
	r, e := s.GetOrderPurchase(ctx, owner, store, scope, "555")
	if e != nil || r == nil || r.PurchaseOrderID != "" || r.CostCNY == nil || *r.CostCNY != "39" || r.PurchaseTrackingNumber != "SF123" {
		t.Fatal(r, e)
	}
	for _, bad := range []string{"cost_cny=NULL", "purchase_tracking_number=''", "cost_source='extension'", "purchase_order_id='12'"} {
		if _, err = db.Exec(ctx, "UPDATE app.meli_order_purchases SET "+bad+" WHERE store_id=$1 AND order_id='555'", store); err == nil {
			t.Fatal("constraint accepted", bad)
		}
	}
	if _, e = s.SaveOrderPurchase(ctx, owner, store, scope, "555", "12345678", "40", &first.UpdatedAt); !errors.Is(e, ErrOrderPurchaseConflict) {
		t.Fatal("overwrote", e)
	}
	if _, e = db.Exec(ctx, `UPDATE app.meli_orders SET order_items='[{},{}]' WHERE store_id=$1 AND order_id='555'`, store); e != nil {
		t.Fatal(e)
	}
	if _, e = save(); !errors.Is(e, ErrTrackingUnavailable) {
		t.Fatal("multi", e)
	}
}

func TestManualProcurementPG17(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var private bool
	if err := db.QueryRow(ctx, `SELECT c.relrowsecurity AND NOT EXISTS (
		SELECT 1 FROM aclexplode(COALESCE(c.relacl, acldefault('r', c.relowner))) AS p WHERE p.grantee = 0
	) FROM pg_class AS c WHERE c.oid = 'app.order_manual_sourcing'::regclass`).Scan(&private); err != nil || !private {
		t.Fatalf("manual sourcing must enable RLS and grant no PUBLIC privileges: private=%v err=%v", private, err)
	}
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated)
	VALUES($1::uuid,'MLB','remote','987654','556','paid','USD',12.34,now(),now())`, store); err != nil {
		t.Fatal(err)
	}
	const link = "https://detail.1688.com/offer/12345678.html"
	const order = "123456789"
	notes := ManualSourcing{Supplier: "供货商", OfferURL: link}
	save := func(id, cost, tracking string, expected *time.Time, v *ManualSourcing) (*OrderPurchase, error) {
		return s.SaveManualProcurement(ctx, owner, store, scope, "556", id, cost, "", tracking, expected, v)
	}
	for _, bad := range []ManualSourcing{{OfferURL: link + "?token=x"}, {OfferURL: "https://detail.1688.com.evil/offer/123.html"}, {Supplier: "bad\nname"}, {FreightCNY: "10.01"}, {FreightCNY: "-1"}, {Dispatched: true}} {
		if _, err := save(order, "10", "", nil, &bad); !errors.Is(err, ErrOrderPurchaseInvalid) {
			t.Fatalf("invalid notes accepted %+v %v", bad, err)
		}
	}
	if p, err := save("", "", "", nil, &notes); err != nil || p != nil || notes.UpdatedAt == nil {
		t.Fatal("pending", p, err)
	}
	var read ManualSourcing
	if p, err := s.GetOrderPurchaseDetails(ctx, owner, store, scope, "556", &read); err != nil || p != nil || read.Supplier != notes.Supplier || read.OfferURL != link {
		t.Fatal("pending affected purchased state", p, read, err)
	}
	if _, err := s.GetOrderPurchaseDetails(ctx, "550e8400-e29b-41d4-a716-446655440000", store, scope, "556", new(ManualSourcing)); !errors.Is(err, ErrOrderNotFound) {
		t.Fatal("cross owner read", err)
	}
	stale := notes
	notes.FreightCNY = "2.30"
	notes.Dispatched = true
	first, err := save(order, "12.00", "SF123", nil, &notes)
	if err != nil || first == nil || *first.CostCNY != "12" || notes.FreightCNY != "2.3" {
		t.Fatal("link", first, notes, err)
	}
	replay := notes
	replay.UpdatedAt = stale.UpdatedAt
	if p, err := save(order, "12", "SF123", nil, &replay); err != nil || !p.UpdatedAt.Equal(first.UpdatedAt) || !replay.UpdatedAt.Equal(*notes.UpdatedAt) {
		t.Fatal("replay", p, err)
	}
	if _, err := save("", "", "", nil, &stale); !errors.Is(err, ErrOrderPurchaseConflict) {
		t.Fatal("stale pending", err)
	}
	stale.Supplier = "stale"
	if _, err := save(order, "13", "SF123", &first.UpdatedAt, &stale); !errors.Is(err, ErrOrderPurchaseConflict) {
		t.Fatal("stale notes", err)
	}
	changed := notes
	changed.Supplier = "wrong"
	if _, err := save("", "10", "SF123", &first.UpdatedAt, &changed); !errors.Is(err, ErrTrackingUnavailable) {
		t.Fatal("multiline guard", err)
	}
	if _, err := s.SaveOrderPurchase(ctx, owner, store, scope, "556", order, "1", &first.UpdatedAt); !errors.Is(err, ErrOrderPurchaseConflict) {
		t.Fatal("old client destroyed freight", err)
	}
	if p, err := s.GetOrderPurchaseDetails(ctx, owner, store, scope, "556", &read); err != nil || !read.Dispatched || read.Supplier != notes.Supplier || !read.UpdatedAt.Equal(*notes.UpdatedAt) || *p.CostCNY != "12" || p.PurchaseTrackingNumber != "SF123" {
		t.Fatal("atomic purchase", p, read, err)
	}
}
