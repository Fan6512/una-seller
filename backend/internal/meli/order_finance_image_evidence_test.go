package meli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
)

// This is the exact pre-0036 expression; do not use the production V2
// constant to seed legacy evidence, or a migration regression could go green.
const legacyImageFinanceEvidence = `encode(sha256(convert_to(jsonb_build_array(
	o.store_id,c.seller_id,o.site_id,o.logistic_type,o.seller_id,o.order_id,o.status,
	o.pack_id,o.shipment_id,extract(epoch from o.date_created),extract(epoch from o.last_updated),
	o.currency_id,o.total_amount,o.order_items,
	o.billing_snapshot->'shipment_id',(o.billing_snapshot->'preview')-'checked_at'
	)::text,'UTF8')),'hex')`

func TestFinanceEvidenceImageMigrationAndRefresh(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	insertBillingTestOrder(t, ctx, db, store, "987654", "80001")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour' WHERE id=$1::uuid`, store)
	exec(`UPDATE app.meli_orders SET pack_id='20001', packing_cost_cny=2,
		order_items='[{"item_id":"MLB123456","title":"Product","quantity":1,"unit_price":"20","currency_id":"USD"}]',
		billing_snapshot='{"shipment_id":"80001","preview":{"order_id":"10001","available":true,"checked_at":"2026-12-01T00:00:00Z"}}'
		WHERE store_id=$1::uuid AND order_id='10001'`, store)
	e := qualifiedBillingEstimateFixture()
	e.OrderID, e.PackID, e.ShipmentID = "10001", "20001", "80001"
	e.PackOrders, e.Billing.OrderID = []string{e.OrderID}, e.OrderID
	for i := range e.Billing.Charges {
		e.Billing.Charges[i].PackID = e.PackID
		e.Billing.Charges[i].SalesRefs[0].OrderID = e.OrderID
		if e.Billing.Charges[i].Subtype == "CCSI" {
			e.Billing.Charges[i].ShipmentID = e.ShipmentID
		}
	}
	net, ok := billingEstimatedNet(e, http.StatusUnauthorized, 1)
	if !ok {
		t.Fatal("estimate fixture rejected")
	}
	stored, err := newStoredBillingEstimate(*net, "")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	// Seed all four legacy proof consumers, then simulate a previous image-only
	// refresh. A stale actual confirmation can be recovered only when the exact
	// historical no-image hash can be reconstructed.
	exec(`UPDATE app.meli_orders o SET
		expected_profit_confirmation=jsonb_build_object('net_usd','4.50','packing_cost_cny','2','source',$2::text,
			'observed_at','2026-12-01T00:00:00Z','evidence',`+legacyImageFinanceEvidence+`),
		order_profit_confirmation=jsonb_build_object('net_usd','7.90','source',$3::text,
			'observed_at','2026-12-01T00:00:00Z','evidence',`+legacyImageFinanceEvidence+`),
		expected_profit_billing_estimate=$4::jsonb || jsonb_build_object('evidence',`+legacyImageFinanceEvidence+`),
		expected_profit_billing_attempt=jsonb_build_object('algorithm',3,'state','done','retry_unix',123,
			'evidence',`+legacyImageFinanceEvidence+`)
		FROM app.meli_store_connections c WHERE c.id=o.store_id AND o.store_id=$1::uuid AND o.order_id='10001'`,
		store, ExpectedNetSellerCenter, OrderProfitNetSellerCenter, string(encoded))
	exec(`UPDATE app.meli_orders SET order_items=jsonb_set(order_items,'{0,image_url}','"https://http2.mlstatic.com/D_123-I.jpg"')
		WHERE store_id=$1::uuid AND order_id='10001'`, store)

	read := func() (OrderExpectedProfit, OrderProfit) {
		t.Helper()
		expected, err := s.GetExpectedOrderProfit(ctx, owner, store, scope, "10001")
		if err != nil {
			t.Fatal(err)
		}
		actual, err := s.GetOrderProfit(ctx, owner, store, scope, "10001")
		if err != nil {
			t.Fatal(err)
		}
		return expected, actual
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	expected, actual := read()
	if expected.NetUSD == nil || *expected.NetUSD != "4.50" || actual.NetUSD == nil || *actual.NetUSD != "7.90" {
		t.Fatalf("legacy manual evidence not recovered: expected=%+v actual=%+v", expected, actual)
	}
	var allBound bool
	var attemptRetry int
	var xmin string
	if err := db.QueryRow(ctx, `SELECT
		(o.expected_profit_confirmation->>'evidence'=`+expectedProfitEvidence+`
		AND o.order_profit_confirmation->>'evidence'=`+expectedProfitEvidence+`
		AND o.expected_profit_billing_estimate->>'evidence'=`+expectedProfitEvidence+`
		AND o.expected_profit_billing_attempt->>'evidence'=`+expectedProfitEvidence+`),
		(o.expected_profit_billing_attempt->>'retry_unix')::int, o.xmin::text
		FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
		WHERE o.store_id=$1::uuid AND o.order_id='10001'`, store).Scan(&allBound, &attemptRetry, &xmin); err != nil {
		t.Fatal(err)
	}
	if !allBound || attemptRetry != 123 {
		t.Fatal("migration did not preserve all proof consumers and retry state")
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var repeatedXmin string
	if err := db.QueryRow(ctx, `SELECT xmin::text FROM app.meli_orders WHERE store_id=$1::uuid AND order_id='10001'`, store).Scan(&repeatedXmin); err != nil {
		t.Fatal(err)
	}
	if repeatedXmin != xmin {
		t.Fatal("repeated migration rewrote already migrated order")
	}

	// Exercise the real image refresh path with an isolated HTTP fixture.
	exec(`UPDATE app.meli_orders SET order_items=jsonb_set(order_items,'{0}',(order_items->0)-'image_url')
		WHERE store_id=$1::uuid AND order_id='10001'`, store)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/marketplace/items/MLB123456" || r.Header.Get("Authorization") == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"MLB123456","seller_id":987654,"site_id":"MLB","secure_thumbnail":"https://http2.mlstatic.com/D_456-I.jpg"}`))
	}))
	defer server.Close()
	s.apiURL = server.URL
	order, err := s.RefreshOrderPrimaryImage(ctx, owner, store, scope, "10001")
	if err != nil || len(order.Items) != 1 || order.Items[0].ImageURL != "https://http2.mlstatic.com/D_456-I.jpg" {
		t.Fatalf("image refresh failed: %+v %v", order, err)
	}
	afterExpected, afterActual := read()
	if afterExpected.NetUSD == nil || *afterExpected.NetUSD != "4.50" ||
		afterActual.NetUSD == nil || *afterActual.NetUSD != "7.90" ||
		afterExpected.Revision != expected.Revision || afterActual.Revision != actual.Revision {
		t.Fatalf("image refresh invalidated financial state: %+v %+v", afterExpected, afterActual)
	}
	// The estimate's calculation proof remains intact after migration.
	exec(`UPDATE app.meli_orders SET expected_profit_confirmation=NULL WHERE store_id=$1::uuid AND order_id='10001'`, store)
	auto, _ := read()
	if auto.NetUSD == nil || *auto.NetUSD != net.Amount || auto.NetSource != ExpectedNetBillingEstimate {
		t.Fatalf("migrated automatic estimate not valid: %+v", auto)
	}
	// A genuine monetary change must invalidate both estimates and confirmations.
	exec(`UPDATE app.meli_orders SET total_amount=21 WHERE store_id=$1::uuid AND order_id='10001'`, store)
	changedExpected, changedActual := read()
	if changedExpected.NetUSD != nil || changedExpected.Reason != "estimate_stale" ||
		changedActual.NetUSD != nil || changedActual.Reason != "net_stale" {
		t.Fatalf("real financial change failed closed: %+v %+v", changedExpected, changedActual)
	}
}

func TestFinanceEvidenceMigrationDoesNotBlessUnprovenLegacyConfirmation(t *testing.T) {
	_, db, _, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	insertBillingTestOrder(t, ctx, db, store, "987654", "80001")
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders o SET
		order_profit_confirmation=jsonb_build_object('net_usd','7.90','source',$2::text,
			'observed_at','2026-12-01T00:00:00Z','evidence',`+legacyImageFinanceEvidence+`)
		FROM app.meli_store_connections c WHERE c.id=o.store_id AND o.store_id=$1::uuid AND o.order_id='10001'`,
		store, OrderProfitNetSellerCenter); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET total_amount=21 WHERE store_id=$1::uuid AND order_id='10001'`, store); err != nil {
		t.Fatal(err)
	}
	var before, after string
	query := `SELECT order_profit_confirmation::text FROM app.meli_orders WHERE store_id=$1::uuid AND order_id='10001'`
	if err := db.QueryRow(ctx, query, store).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, query, store).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatal("unproven legacy confirmation changed")
	}
}

func TestFinanceEvidenceMigrationPreservesMixedImageHistory(t *testing.T) {
	_, db, _, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	insertBillingTestOrder(t, ctx, db, store, "987654", "80001")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// The old confirmation can include some already-cached images. A later
	// image-only change cannot safely be reconstructed from the current row
	// unless its exact V1 preimage is available.
	exec(`UPDATE app.meli_orders SET
		order_items='[{"item_id":"MLB123456","quantity":1,"unit_price":"10","currency_id":"USD","image_url":"https://http2.mlstatic.com/D_123-I.jpg"},{"item_id":"MLB654321","quantity":1,"unit_price":"10","currency_id":"USD"}]',
		packing_cost_cny=2.5
		WHERE store_id=$1::uuid AND order_id='10001'`, store)
	exec(`UPDATE app.meli_orders o SET
		order_profit_confirmation=jsonb_build_object('net_usd','7.90','source',$2::text,
			'observed_at','2026-12-01T00:00:00Z','evidence',`+legacyImageFinanceEvidence+`)
		FROM app.meli_store_connections c WHERE c.id=o.store_id AND o.store_id=$1::uuid AND o.order_id='10001'`,
		store, OrderProfitNetSellerCenter)
	exec(`UPDATE app.meli_orders SET order_items=jsonb_set(order_items,'{1,image_url}','"https://http2.mlstatic.com/D_456-I.jpg"')
		WHERE store_id=$1::uuid AND order_id='10001'`, store)
	// A second V1 record was written after both images were cached and still
	// exactly matches the current full V1 payload.
	exec(`UPDATE app.meli_orders o SET
		expected_profit_confirmation=jsonb_build_object('net_usd','4.50','source',$2::text,
			'observed_at','2026-12-02T00:00:00Z','packing_cost_cny','2.5','evidence',`+legacyImageFinanceEvidence+`)
		FROM app.meli_store_connections c WHERE c.id=o.store_id AND o.store_id=$1::uuid AND o.order_id='10001'`,
		store, ExpectedNetSellerCenter)
	const snapshot = `SELECT order_profit_confirmation::text,
		(expected_profit_confirmation-'evidence')::text,
		expected_profit_confirmation::text, packing_cost_cny::text
		FROM app.meli_orders WHERE store_id=$1::uuid AND order_id='10001'`
	var staleBefore, manualBefore, v1Confirmation, packingBefore string
	if err := db.QueryRow(ctx, snapshot, store).Scan(&staleBefore, &manualBefore, &v1Confirmation, &packingBefore); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var staleAfter, manualAfter, v2Confirmation, packingAfter string
	if err := db.QueryRow(ctx, snapshot, store).Scan(&staleAfter, &manualAfter, &v2Confirmation, &packingAfter); err != nil {
		t.Fatal(err)
	}
	if staleAfter != staleBefore || manualAfter != manualBefore || packingAfter != packingBefore || v2Confirmation == v1Confirmation {
		t.Fatal("migration failed to preserve independent confirmation payloads and costs")
	}
	var v1Matches, v2Matches bool
	const scopeQuery = ` FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
		WHERE o.store_id=$1::uuid AND o.order_id='10001'`
	if err := db.QueryRow(ctx, `SELECT expected_profit_confirmation->>'evidence'=`+legacyImageFinanceEvidence+`,
		expected_profit_confirmation->>'evidence'=`+expectedProfitEvidence+scopeQuery, store).Scan(&v1Matches, &v2Matches); err != nil {
		t.Fatal(err)
	}
	if v1Matches || !v2Matches {
		t.Fatal("V2 proof must not be treated as V1 evidence")
	}
	// Model the narrow pre-resume rollback: restore the exact saved V1
	// confirmation with all other order data frozen. This is not a live
	// production rollback rehearsal and must not be used after new writes.
	exec(`UPDATE app.meli_orders SET expected_profit_confirmation=$2::jsonb
		WHERE store_id=$1::uuid AND order_id='10001'`, store, v1Confirmation)
	if err := db.QueryRow(ctx, `SELECT expected_profit_confirmation->>'evidence'=`+legacyImageFinanceEvidence+scopeQuery, store).Scan(&v1Matches); err != nil {
		t.Fatal(err)
	}
	if !v1Matches {
		t.Fatal("exact frozen V1 restoration did not restore legacy proof")
	}
}
