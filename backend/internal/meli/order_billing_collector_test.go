package meli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collectors/billing"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestBillingCollectorBatchResumeAndProfit(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// Historical synthetic date isolates the collector's date window from
	// other tests sharing the PG instance. Provider requests use httptest.
	now := time.Date(2001, 2, 3, 12, 0, 0, 0, time.UTC)
	created := now.Add(-3 * time.Hour)
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
		(store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated,order_items)
		VALUES($1,'MLB','remote','987654','10001','20001','80001','paid','USD',11.28,$2,$2,
		'[{"quantity":1,"unit_price":"11.28","currency_id":"USD"}]'),
		($1,'MLB','remote','987654','10002','20002','80002','paid','USD',48.07,$2,$2,
		'[{"quantity":1,"unit_price":"8.74","currency_id":"USD"}]'),
		($1,'MLB','remote','987654','10003','20003','80003','cancelled','USD',20,$2,$2,
		'[{"quantity":1,"unit_price":"20","currency_id":"USD"}]'),
		($1,'MLB','remote','987654','10004','20004','80004','cancelled','USD',15,$2,$2,
		'[{"quantity":1,"unit_price":"15","currency_id":"USD"}]')`, store, created); err != nil {
		t.Fatal(err)
	}
	// Seed legacy successful, unfinished, and rejected collector states.
	// They are all derived/re-fetchable and must be discarded by the clean break.
	// The cancelled row also carries user confirmations and packing cost, which
	// must survive the reset unchanged.
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET
		expected_profit_confirmation='{"net_usd":"7.90"}'::jsonb,
		order_profit_confirmation='{"net_usd":"7.90"}'::jsonb,
		packing_cost_cny=2.00
		WHERE store_id=$1 AND order_id='10003'`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders o SET
		expected_profit_billing_attempt = CASE o.order_id
			WHEN '10001' THEN jsonb_build_object(
				'evidence',`+expectedProfitEvidence+`,'state','done',
				'billing_attempts',1,'relation_attempts',1,'retry_unix',0)
			WHEN '10002' THEN jsonb_build_object(
				'evidence',`+expectedProfitEvidence+`,'state','billing_read',
				'billing_attempts',1,'relation_attempts',0,'retry_unix',0,
				'preview',jsonb_build_object('order_id','10002','available',true,'checked_at',$2::timestamptz))
			WHEN '10003' THEN jsonb_build_object(
				'evidence',`+expectedProfitEvidence+`,'state','review',
				'billing_attempts',3,'relation_attempts',3,'retry_unix',0,
				'reason','estimate_gate_rejected') || '{"algorithm":2}'::jsonb
			ELSE jsonb_build_object(
				'evidence',`+expectedProfitEvidence+`,'state','pending',
				'billing_attempts',1,'relation_attempts',0,'retry_unix',0)
				|| '{"algorithm":0}'::jsonb
		END,
		expected_profit_billing_estimate=jsonb_build_object('amount_usd','99.99','source','billing_estimate')
		FROM app.meli_store_connections c
		WHERE c.id=o.store_id AND o.store_id=$1 AND o.order_id IN ('10001','10002','10003','10004')`, store, created); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatalf("apply one-time legacy Billing reset: %v", err)
	}
	var cleared int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_orders
		WHERE store_id=$1 AND order_id IN ('10001','10002','10003','10004')
		AND expected_profit_billing_attempt IS NULL
		AND expected_profit_billing_estimate IS NULL`, store).Scan(&cleared); err != nil || cleared != 4 {
		t.Fatalf("pre-v3 Billing states not reset: cleared=%d err=%v", cleared, err)
	}
	var preserved bool
	if err := db.QueryRow(ctx, `SELECT expected_profit_confirmation='{"net_usd":"7.90"}'::jsonb
		AND order_profit_confirmation='{"net_usd":"7.90"}'::jsonb
		AND packing_cost_cny=2.00
		FROM app.meli_orders WHERE store_id=$1 AND order_id='10003'`, store).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("manual/actual confirmations or packing cost changed: preserved=%v err=%v", preserved, err)
	}
	billingCalls, relationCalls, manualBillingCalls := 0, 0, 0
	failOnce := true
	record := func(order, pack, shipment, feeID, shippingID int) string {
		if order == 10001 {
			return fmt.Sprintf(`{"order_id":%d,"payment_info":[{"payment_id":90001,"status":"approved","money_release_status":"released","tax_details":[]}],"sale_fee":null,"details":[{"charge_info":{"detail_id":%d,"detail_type":"CHARGE","detail_sub_type":"CCSI","detail_amount":11.10,"debited_from_operation":"YES"},"shipping_info":{"pack_id":%d,"shipping_id":%d},"sales_info":[{"order_id":%d,"operation_id":90001}],"currency_info":{"currency_id":"USD"}}]}`,
				order, shippingID, pack, shipment, order)
		}
		return fmt.Sprintf(`{"order_id":%d,"payment_info":[{"payment_id":90001,"status":"approved","money_release_status":"released","tax_details":[]}],"sale_fee":null,
		"details":[
		{"charge_info":{"detail_id":%d,"detail_type":"CHARGE","detail_sub_type":"CVMPI","detail_amount":1.09,"debited_from_operation":"YES"},"shipping_info":{"pack_id":%d},"sales_info":[{"order_id":%d,"operation_id":90001}],"currency_info":{"currency_id":"USD"}},
		{"charge_info":{"detail_id":%d,"detail_type":"CHARGE","detail_sub_type":"CCSI","detail_amount":10.78,"debited_from_operation":"YES"},"shipping_info":{"pack_id":%d,"shipping_id":%d},"sales_info":[{"order_id":%d,"operation_id":90001}],"currency_info":{"currency_id":"USD"}}]}`,
			order, feeID, pack, order, shippingID, pack, shipment, order)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected provider request")
			w.WriteHeader(403)
			return
		}
		path := r.URL.Path
		switch {
		case path == "/billing/integration/group/ML/order/details":
			if r.URL.Query().Get("order_ids") == "10001" && r.URL.Query().Get("seller_id") == "987654" {
				manualBillingCalls++
				fmt.Fprintf(w, `{"results":[%s]}`, record(10001, 20001, 80001, 101, 102))
				return
			}
			billingCalls++
			if r.URL.Query().Get("order_ids") != "10001,10002" || r.URL.Query().Get("seller_id") != "987654" {
				t.Errorf("not a scoped batch: %s", r.URL.RawQuery)
			}
			fmt.Fprintf(w, `{"results":[%s,%s]}`, record(10001, 20001, 80001, 101, 102), record(10002, 20002, 80002, 103, 104))
		case strings.HasPrefix(path, "/marketplace/shipments/") && strings.HasSuffix(path, "/costs"):
			relationCalls++
			if failOnce {
				failOnce = false
				w.WriteHeader(429)
				return
			}
			if strings.Contains(path, "/80001/") {
				fmt.Fprint(w, `{"currency_id":"USD","senders":[{"user_id":987654,"cost":3.38}],"receiver":{"cost":7.72}}`)
			} else {
				fmt.Fprint(w, `{"currency_id":"USD","senders":[{"user_id":987654,"cost":3.15}],"receiver":{"cost":7.63}}`)
			}
		case path == "/marketplace/orders/pack/20001":
			relationCalls++
			fmt.Fprint(w, `{"id":20001,"shipment":{"id":80001},"orders":[{"id":10001}]}`)
		case path == "/marketplace/orders/pack/20002":
			relationCalls++
			fmt.Fprint(w, `{"id":20002,"shipment":{"id":80002},"orders":[{"id":10002}]}`)
		case strings.HasPrefix(path, "/shipments/") && strings.HasSuffix(path, "/orders"):
			relationCalls++
			w.WriteHeader(401)
		default:
			t.Errorf("unexpected endpoint %s", path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	firstPass := billingPassStats{}
	if err := s.refreshBillingEstimatesPass(ctx, now, &firstPass); err == nil || billingCalls != 1 || relationCalls != 1 || firstPass.targets != 2 || firstPass.done != 0 || firstPass.review != 0 {
		t.Fatalf("expected one batch then rate limit: %v, %d/%d", err, billingCalls, relationCalls)
	}
	// The simulated scheduler advances two hours; the existing HTTP gate
	// uses wall time, so expire its synthetic five-second cooldown as well.
	s.orderRetryUntil = time.Time{}
	secondPass := billingPassStats{}
	if err := s.refreshBillingEstimatesPass(ctx, now.Add(billing.RetryInterval), &secondPass); err != nil || billingCalls != 1 || secondPass.targets != 2 || secondPass.done != 2 || secondPass.review != 0 {
		t.Fatalf("resume refetched Billing: %v, calls=%d", err, billingCalls)
	}
	// Re-running the idempotent migration must not clear current algorithm-3
	// attempts or their newly fetched estimates.
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatalf("reapply legacy Billing reset: %v", err)
	}
	var current int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_orders
		WHERE store_id=$1 AND order_id IN ('10001','10002')
		AND expected_profit_billing_attempt->>'algorithm'='3'
		AND expected_profit_billing_estimate IS NOT NULL`, store).Scan(&current); err != nil || current != 2 {
		t.Fatalf("current Billing estimates were cleared by migration: current=%d err=%v", current, err)
	}
	after := relationCalls
	if err := s.refreshBillingEstimates(ctx, now.Add(2*billing.RetryInterval)); err != nil || billingCalls != 1 || relationCalls != after {
		t.Fatalf("processed batch repeated: %v", err)
	}
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	out, err := s.GetExpectedOrderProfit(ctx, owner, store, scope, "10001")
	if err != nil || out.NetUSD == nil || *out.NetUSD != "7.90" || out.NetSource != ExpectedNetBillingEstimate || out.NetRisk != BillingEstimateShipmentUnknown || out.Profit != nil || out.HasConfirmation {
		t.Fatalf("estimated net: %+v %v", out, err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_order_purchases
		(store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny)
		VALUES($1,'MLB','remote','987654','10001','12345678',20)`, store); err != nil {
		t.Fatal(err)
	}
	rateWrite, err := db.Exec(ctx, `INSERT INTO app.daily_usd_cny_rates
		(accounting_day,observation_day,raw_rate,locked_rate,source)
		VALUES('2001-02-03','2001-02-02',6.68,6.6,'frankfurter_v2_ecb') ON CONFLICT DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}
	if rateWrite.RowsAffected() == 1 {
		defer db.Exec(context.Background(), `DELETE FROM app.daily_usd_cny_rates WHERE accounting_day='2001-02-03'`)
	}
	out, err = s.SetExpectedProfitExtraCost(ctx, owner, store, scope, "10001", out.Revision, "0")
	if err != nil || out.Profit == nil || out.Profit.ProfitCNY != "32.14" || out.HasConfirmation {
		t.Fatalf("cost-only estimated profit: %+v %v", out, err)
	}
	summary, err := s.OperationsSummary(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	summary.CheckedAt = now
	sales, err := s.operationsSales(ctx, owner, store, "MLB", summary)
	if err != nil || sales.ProfitOrders != 0 || sales.ExpectedProfitCNY != nil || sales.BillingEstimatedOrders != 1 ||
		sales.BillingEstimatedProfitCNY == nil || *sales.BillingEstimatedProfitCNY != "32.14" {
		t.Fatalf("estimated rollup: %+v %v", sales, err)
	}
	// First manual cache population after a fresh Collector estimate must not
	// invalidate identical financial evidence or reopen a completed attempt.
	// Retain the original calculation observation, digest, counters and risk.
	var oldEstimate, oldAttempt string
	var noSnapshot bool
	if err := db.QueryRow(ctx, `SELECT expected_profit_billing_estimate::text,
 expected_profit_billing_attempt::text,billing_snapshot IS NULL
 FROM app.meli_orders WHERE store_id=$1 AND order_id='10001'`, store).
		Scan(&oldEstimate, &oldAttempt, &noSnapshot); err != nil || !noSnapshot {
		t.Fatalf("fresh collector precondition: %v, no snapshot=%v", err, noSnapshot)
	}
	oldRevision := out.Revision
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET order_profit_confirmation='{"sentinel":true}'::jsonb
 WHERE store_id=$1 AND order_id='10001'`, store); err != nil {
		t.Fatal(err)
	}
	var refreshed BillingOrderPreview
	for i := 0; i < 2; i++ {
		page, err := s.PreviewOrderBilling(ctx, owner, store, scope, []string{"10001"})
		if err != nil || len(page.Items) != 1 || page.Items[0].CheckedAt == nil {
			t.Fatalf("manual refresh %d: %+v %v", i, page, err)
		}
		refreshed = page.Items[0]
		out, err = s.GetExpectedOrderProfit(ctx, owner, store, scope, "10001")
		if err != nil || out.Profit == nil || out.Profit.ProfitCNY != "32.14" || out.Reason != "ready_estimate" ||
			out.NetRisk != BillingEstimateShipmentUnknown || out.HasConfirmation || out.Revision == oldRevision {
			t.Fatalf("manual refresh lost valid estimate: %+v %v", out, err)
		}
	}
	var unchanged bool
	if err := db.QueryRow(ctx, `SELECT
 (o.expected_profit_billing_estimate-'evidence')=($2::jsonb-'evidence')
 AND (o.expected_profit_billing_attempt-'evidence')=($3::jsonb-'evidence')
 AND o.expected_profit_billing_estimate->>'evidence'=`+expectedProfitEvidence+`
 AND o.expected_profit_billing_attempt->>'evidence'=`+expectedProfitEvidence+`
 AND o.expected_profit_confirmation IS NULL AND o.order_profit_confirmation='{"sentinel":true}'::jsonb
 FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
 WHERE o.store_id=$1 AND o.order_id='10001'`, store, oldEstimate, oldAttempt).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("rebind altered calculation, budget or confirmation: %v %v", unchanged, err)
	}
	after = relationCalls
	if err := s.refreshBillingEstimates(ctx, now.Add(2*billing.RetryInterval)); err != nil ||
		billingCalls != 1 || manualBillingCalls != 2 || relationCalls != after {
		t.Fatalf("identical manual preview reopened completed work: %v", err)
	}
	sales, err = s.operationsSales(ctx, owner, store, "MLB", summary)
	if err != nil || sales.BillingEstimatedOrders != 1 || sales.BillingEstimatedProfitCNY == nil ||
		*sales.BillingEstimatedProfitCNY != "32.14" {
		t.Fatalf("refresh broke estimated rollup: %+v %v", sales, err)
	}
	// Capture the old revision as if a Collector had already started. A real
	// fee change invalidates it; an earlier response must not undo the change.
	staleTarget := billingCollectionTarget{owner: owner, store: store, scope: scope, order: "10001", revision: out.Revision}
	changed := refreshed
	shipping := *changed.Shipping
	shipping.SellerNetCostUSD = "4.00"
	changed.Shipping = &shipping
	parent := billingTestSeller(t, ctx, db, store)
	started := time.Now().UTC().Add(time.Second)
	if _, err := s.saveOrderBillingSnapshot(ctx, owner, store, scope, "987654", parent, "80001", started, changed); err != nil {
		t.Fatal(err)
	}
	out, err = s.GetExpectedOrderProfit(ctx, owner, store, scope, "10001")
	if err != nil || out.Profit != nil || out.NetUSD != nil || out.Reason != "estimate_stale" {
		t.Fatalf("changed fee retained old estimate: %+v %v", out, err)
	}
	if err := s.saveBillingCollectionState(ctx, billingCollectionWork{target: staleTarget}, false, nil); !errors.Is(err, ErrOrderAuthorizationChanged) {
		t.Fatalf("stale Collector CAS overwrote current evidence: %v", err)
	}
	late, err := s.saveOrderBillingSnapshot(ctx, owner, store, scope, "987654", parent, "80001", started.Add(-time.Second), refreshed)
	if err != nil || late.Shipping == nil || late.Shipping.SellerNetCostUSD != "4.00" {
		t.Fatalf("late snapshot overwrote changed fee: %+v %v", late, err)
	}
	out, err = s.GetExpectedOrderProfit(ctx, owner, store, scope, "10001")
	if err != nil || out.Profit != nil || out.Reason != "estimate_stale" {
		t.Fatalf("late snapshot resurrected stale estimate: %+v %v", out, err)
	}
	targets, err := s.billingCollectionTargets(ctx, now.Add(2*billing.RetryInterval))
	if err != nil || len(targets) != 1 || targets[0].order != "10001" {
		t.Fatalf("changed bill did not reopen natural work: %+v %v", targets, err)
	}
	// Restore the exact financial input for the existing shared-shipment test.
	if _, err := s.saveOrderBillingSnapshot(ctx, owner, store, scope, "987654", parent, "80001", started.Add(time.Second), refreshed); err != nil {
		t.Fatal(err)
	}
	out, err = s.GetExpectedOrderProfit(ctx, owner, store, scope, "10001")
	if err != nil || out.Profit == nil || out.Profit.ProfitCNY != "32.14" {
		t.Fatalf("exact original evidence not restored: %+v %v", out, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET shipment_id='80001' WHERE store_id=$1 AND order_id='10002'`, store); err != nil {
		t.Fatal(err)
	}
	out, err = s.GetExpectedOrderProfit(ctx, owner, store, scope, "10001")
	if err != nil || out.NetUSD != nil || out.Profit != nil {
		t.Fatalf("known sharing did not invalidate estimate: %+v %v", out, err)
	}

	// Simulate a process that stopped after reserving its final attempt.
	// Both phases must become visible review states without another GET.
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET shipment_id='80002'
		WHERE store_id=$1 AND order_id='10002'`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders o SET
		expected_profit_billing_estimate=NULL,
		expected_profit_billing_attempt=jsonb_build_object('evidence',`+expectedProfitEvidence+`,
			'state',CASE WHEN o.order_id='10001' THEN 'pending' ELSE 'billing_read' END,
			'billing_attempts',3,'relation_attempts',3,'retry_unix',0)
		FROM app.meli_store_connections c WHERE c.id=o.store_id AND o.store_id=$1
		AND o.order_id IN ('10001','10002')`, store); err != nil {
		t.Fatal(err)
	}
	exhaustedPass := billingPassStats{}
	if err := s.refreshBillingEstimatesPass(ctx, now.Add(3*billing.RetryInterval), &exhaustedPass); err != nil || billingCalls != 1 || relationCalls != after || exhaustedPass.targets != 2 || exhaustedPass.done != 0 || exhaustedPass.review != 2 {
		t.Fatalf("exhausted attempts made a request: %v", err)
	}
	for _, id := range []string{"10001", "10002"} {
		got, err := s.GetExpectedOrderProfit(ctx, owner, store, scope, id)
		if err != nil || got.Reason != "billing_review" || got.CollectionReason != "attempts_exhausted" || got.Profit != nil {
			t.Fatalf("exhausted attempt not visible: %+v %v", got, err)
		}
	}
	// Local contention before a GET must not consume the Billing budget.
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET expected_profit_billing_attempt=NULL,billing_snapshot=NULL
		WHERE store_id=$1 AND order_id='10001'`, store); err != nil {
		t.Fatal(err)
	}
	s.orderRequests.Lock()
	busyPass := billingPassStats{}
	busyErr := s.refreshBillingEstimatesPass(ctx, now.Add(4*billing.RetryInterval), &busyPass)
	s.orderRequests.Unlock()
	if busyErr == nil || busyPass.retries != 3 || billingCalls != 1 || relationCalls != after {
		t.Fatalf("local busy request: %v", busyErr)
	}
	var attempts int
	var reason string
	if err := db.QueryRow(ctx, `SELECT (expected_profit_billing_attempt->>'billing_attempts')::int,
		expected_profit_billing_attempt->>'reason' FROM app.meli_orders
		WHERE store_id=$1 AND order_id='10001'`, store).Scan(&attempts, &reason); err != nil || attempts != 0 || reason != "request_busy" {
		t.Fatalf("busy consumed budget: %d/%s %v", attempts, reason, err)
	}
}

func TestBillingCollectionTargetsFairlyInterleaveScopes(t *testing.T) {
	s, db, _, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=$2::jsonb WHERE id=$1::uuid`, store,
		`[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987655,"site_id":"MLM","logistic_type":"remote"}]`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	created := now.Add(-24 * time.Hour)
	for i := 0; i < 6; i++ {
		for _, scope := range []struct{ site, seller string }{{"MLB", "987654"}, {"MLM", "987655"}} {
			orderID := fmt.Sprintf("%d", 31000+i*2)
			packID := fmt.Sprintf("%d", 41000+i*2)
			shipmentID := fmt.Sprintf("%d", 51000+i*2)
			if scope.site == "MLM" {
				orderID = fmt.Sprintf("%d", 31001+i*2)
				packID = fmt.Sprintf("%d", 41001+i*2)
				shipmentID = fmt.Sprintf("%d", 51001+i*2)
			}
			if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
				(store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated,order_items)
				VALUES($1,$2,'remote',$3,$4,$5,$6,'paid','USD',10,$7,$7,
				'[{"quantity":1,"unit_price":"10.00","currency_id":"USD"}]')`,
				store, scope.site, scope.seller, orderID, packID, shipmentID, created); err != nil {
				t.Fatal(err)
			}
		}
	}
	targets, err := s.billingCollectionTargets(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != billing.MaxBatch {
		t.Fatalf("global batch size=%d, want %d", len(targets), billing.MaxBatch)
	}
	counts := map[string]int{}
	for i, target := range targets {
		counts[target.scope.Site]++
		want := "MLB"
		if i%2 == 1 {
			want = "MLM"
		}
		if target.scope.Site != want {
			t.Fatalf("scope fairness order[%d]=%s, want %s", i, target.scope.Site, want)
		}
	}
	if counts["MLB"] != 5 || counts["MLM"] != 5 {
		t.Fatalf("global ten-order budget was not fairly shared: %+v", counts)
	}
	// A scope that was just scheduled should yield the next pass to a scope
	// whose due orders have not yet consumed this collector's budget.
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders o SET expected_profit_billing_attempt=jsonb_build_object(
		'evidence',`+expectedProfitEvidence+`, 'state','pending','retry_unix',$3::bigint)
		FROM app.meli_store_connections c WHERE c.id=o.store_id AND o.store_id=$1::uuid AND o.order_id=$2`, store, "31000", now.Unix()+int64(2*time.Hour/time.Second)); err != nil {
		t.Fatal(err)
	}
	nextTargets, err := s.billingCollectionTargets(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(nextTargets) != billing.MaxBatch {
		t.Fatalf("next pass batch size=%d, want %d", len(nextTargets), billing.MaxBatch)
	}
	for i, target := range nextTargets {
		want := "MLM"
		if i%2 == 1 {
			want = "MLB"
		}
		if target.scope.Site != want {
			t.Fatalf("least-recently scheduled scope order[%d]=%s, want %s", i, target.scope.Site, want)
		}
	}
}

func TestBillingCollectorMultiScopeFailureIsolation(t *testing.T) {
	s, db, _, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	now := time.Date(2002, 2, 3, 12, 0, 0, 0, time.UTC)
	created := now.Add(-3 * time.Hour)
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour',marketplaces=$2::jsonb WHERE id=$1::uuid`, store,
		`[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987655,"site_id":"MLM","logistic_type":"remote"}]`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		for j, site := range []string{"MLB", "MLM"} {
			id := fmt.Sprint(32000 + i*2 + j)
			if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
				(store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated,order_items)
				VALUES($1,$2,'remote',$3,$4,$5,$6,'paid','USD',11.28,$7,$7,
				'[{"quantity":1,"unit_price":"11.28","currency_id":"USD"}]')`,
				store, site, fmt.Sprint(987654+j), id, fmt.Sprint(42000+i*2+j), fmt.Sprint(52000+i*2+j), created); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A separate manually confirmed eligible order must never be selected.
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
		(store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated,order_items,expected_profit_confirmation,order_profit_confirmation,packing_cost_cny)
		VALUES($1,'MLB','remote','987654','32999','42999','52999','paid','USD',11.28,$2,$2,
		'[{"quantity":1,"unit_price":"11.28","currency_id":"USD"}]','{"net_usd":"7.90"}','{"net_usd":"7.90"}',2.00)`, store, created); err != nil {
		t.Fatal(err)
	}
	var batches []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/billing/integration/group/ML/order/details" {
			ids := r.URL.Query().Get("order_ids")
			seller := r.URL.Query().Get("seller_id")
			batches = append(batches, seller+":"+ids)
			if seller == "987654" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if seller != "987655" {
				t.Errorf("unexpected seller %s", seller)
				w.WriteHeader(400)
				return
			}
			var records []string
			for _, id := range strings.Split(ids, ",") {
				var order int
				if _, err := fmt.Sscan(id, &order); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				records = append(records, fmt.Sprintf(`{"order_id":%d,"payment_info":[{"payment_id":90001,"status":"approved","money_release_status":"released","tax_details":[]}],"sale_fee":null,"details":[{"charge_info":{"detail_id":%d,"detail_type":"CHARGE","detail_sub_type":"CV","detail_amount":1.09,"debited_from_operation":"YES"},"shipping_info":{"pack_id":%d},"sales_info":[{"order_id":%d,"operation_id":90001}],"currency_info":{"currency_id":"USD"}},{"charge_info":{"detail_id":%d,"detail_type":"CHARGE","detail_sub_type":"CCSI","detail_amount":11.10,"debited_from_operation":"YES"},"shipping_info":{"pack_id":%d,"shipping_id":%d},"sales_info":[{"order_id":%d,"operation_id":90001}],"currency_info":{"currency_id":"USD"}}]}`,
					order, order+70000, order+10000, order, order+60000, order+10000, order+20000, order))
			}
			fmt.Fprintf(w, `{"results":[%s]}`, strings.Join(records, ","))
			return
		}
		switch {
		case strings.HasPrefix(path, "/marketplace/shipments/") && strings.HasSuffix(path, "/costs"):
			fmt.Fprint(w, `{"currency_id":"USD","senders":[{"user_id":987655,"cost":3.38}],"receiver":{"cost":7.72}}`)
		case strings.HasPrefix(path, "/marketplace/orders/pack/"):
			var pack int
			if _, err := fmt.Sscan(strings.TrimPrefix(path, "/marketplace/orders/pack/"), &pack); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			fmt.Fprintf(w, `{"id":%d,"shipment":{"id":%d},"orders":[{"id":%d}]}`, pack, pack+10000, pack-10000)
		case strings.HasPrefix(path, "/shipments/") && strings.HasSuffix(path, "/orders"):
			w.WriteHeader(401)
		default:
			t.Errorf("unexpected endpoint %s", path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	// Insufficient pass budget must not reserve even the first Billing batch.
	short, stop := context.WithTimeout(ctx, 10*time.Second)
	shortStats := billingPassStats{}
	shortErr := s.refreshBillingEstimatesPass(short, now, &shortStats)
	stop()
	if shortErr != nil || shortStats.targets != 10 || len(batches) != 0 || billingPassResult(shortStats, shortErr) != "deferred" {
		t.Fatalf("short pass made Billing requests: stats=%+v batches=%v err=%v", shortStats, batches, shortErr)
	}
	var reserved int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_orders WHERE store_id=$1::uuid AND expected_profit_billing_attempt IS NOT NULL`, store).Scan(&reserved); err != nil || reserved != 0 {
		t.Fatalf("short pass consumed Billing attempts: %d %v", reserved, err)
	}
	stats := billingPassStats{}
	err := s.refreshBillingEstimatesPass(ctx, now, &stats)
	if err == nil || billingPassResult(stats, err) != "partial" || stats.targets != 10 || stats.done != 5 || stats.review != 0 || len(batches) != 2 ||
		batches[0] != "987654:32000,32002,32004,32006,32008" ||
		batches[1] != "987655:32001,32003,32005,32007,32009" {
		t.Fatalf("scope isolation or budget failed: stats=%+v batches=%v err=%v", stats, batches, err)
	}
	var failed, processed, untouched int
	if err := db.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE site_id='MLB' AND expected_profit_billing_attempt->>'state'='pending' AND expected_profit_billing_attempt->>'billing_attempts'='1'),
		count(*) FILTER (WHERE site_id='MLM' AND expected_profit_billing_attempt->>'state'='done' AND expected_profit_billing_attempt->>'relation_attempts'='1' AND expected_profit_billing_estimate->>'amount_usd'='6.81'),
		count(*) FILTER (WHERE expected_profit_billing_attempt IS NULL AND order_id IN ('32010','32011'))
		FROM app.meli_orders WHERE store_id=$1::uuid`, store).Scan(&failed, &processed, &untouched); err != nil {
		t.Fatal(err)
	}
	if failed != 5 || processed != 5 || untouched != 2 {
		t.Fatalf("unexpected persisted states: failed=%d processed=%d untouched=%d", failed, processed, untouched)
	}
	var preserved bool
	if err := db.QueryRow(ctx, `SELECT expected_profit_confirmation='{"net_usd":"7.90"}'::jsonb
		AND order_profit_confirmation='{"net_usd":"7.90"}'::jsonb AND packing_cost_cny=2
		AND expected_profit_billing_attempt IS NULL FROM app.meli_orders WHERE store_id=$1::uuid AND order_id='32999'`, store).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("manual data changed: %t %v", preserved, err)
	}
	// At the next five-minute pass, genuine provider failures remain backed
	// off; only the two untouched orders are due. No new provider read here.
	early, err := s.billingCollectionTargets(ctx, now.Add(billing.Interval))
	if err != nil || len(early) != 2 {
		t.Fatalf("five-minute schedule reopened provider failures: %d %v", len(early), err)
	}
	for _, target := range early {
		if target.order != "32010" && target.order != "32011" {
			t.Fatalf("early retry selected %s", target.order)
		}
	}
	// A failed second reservation must roll back the first row as well.
	targets, err := s.billingCollectionTargets(ctx, now)
	if err != nil || len(targets) != 2 {
		t.Fatalf("remaining orders: %d %v", len(targets), err)
	}
	first := billingCollectionWork{target: targets[0], attempt: billingCollectionAttempt{Evidence: targets[0].evidence, Algorithm: billingEstimateAlgorithmVersion}}
	bad := first
	bad.target.store = "invalid-uuid"
	if _, err := s.reserveBillingCollectionBatch(ctx, []billingCollectionWork{first, bad}, now.Add(billing.RetryInterval).Unix()); err == nil {
		t.Fatal("invalid reservation unexpectedly succeeded")
	}
	var unchanged bool
	if err := db.QueryRow(ctx, `SELECT expected_profit_billing_attempt IS NULL FROM app.meli_orders WHERE store_id=$1::uuid AND order_id=$2`, store, first.target.order).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("failed batch preparation consumed attempt: %t %v", unchanged, err)
	}
	// Local interruption refunds and shortens the retry; upstream cooldown
	// refunds unsent attempts without shortening the two-hour backoff.
	for _, tc := range []struct {
		name   string
		sent   bool
		cause  error
		count  int
		delay  time.Duration
		reason string
	}{
		{"unsent_pause", false, ErrStoreOperationsPaused, 0, billing.Interval, "store_paused"},
		{"partial_sent_pause", true, ErrStoreOperationsPaused, 1, billing.RetryInterval, "store_paused"},
		{"unsent_timeout", false, context.DeadlineExceeded, 0, billing.Interval, "request_interrupted"},
		{"sent_timeout", true, context.DeadlineExceeded, 1, billing.RetryInterval, "request_interrupted"},
		{"unsent_429", false, &OrderRateLimitError{}, 0, billing.RetryInterval, "rate_limited"},
		{"sent_429", true, &OrderRateLimitError{}, 1, billing.RetryInterval, "rate_limited"},
	} {
		batch, err := s.reserveBillingCollectionBatch(ctx, []billingCollectionWork{first}, now.Add(billing.RetryInterval).Unix())
		if err != nil || len(batch) != 1 {
			t.Fatalf("reserve: %d %v", len(batch), err)
		}
		if err := s.finishBillingCollectionFailure(ctx, batch, false, tc.sent, tc.cause, now); err != nil {
			t.Fatalf("timeout cleanup: %v", err)
		}
		var count int
		var retryUnix int64
		var reason string
		if err := db.QueryRow(ctx, `SELECT (expected_profit_billing_attempt->>'billing_attempts')::int,
			(expected_profit_billing_attempt->>'retry_unix')::bigint, expected_profit_billing_attempt->>'reason'
			FROM app.meli_orders WHERE store_id=$1::uuid AND order_id=$2`, store, first.target.order).Scan(&count, &retryUnix, &reason); err != nil {
			t.Fatal(err)
		}
		if count != tc.count || retryUnix != now.Add(tc.delay).Unix() || reason != tc.reason {
			t.Fatalf("%s: count=%d want=%d retry=%d want=%d reason=%s want=%s", tc.name, count, tc.count, retryUnix, now.Add(tc.delay).Unix(), reason, tc.reason)
		}
	}
}

func TestBillingCollectorStopsAfterFailurePersistenceError(t *testing.T) {
	s, db, _, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	now := time.Date(2003, 2, 3, 12, 0, 0, 0, time.UTC)
	created := now.Add(-3 * time.Hour)
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour',marketplaces=$2::jsonb WHERE id=$1::uuid`, store,
		`[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987655,"site_id":"MLM","logistic_type":"remote"}]`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
		(store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated,order_items)
		VALUES($1,'MLB','remote','987654','33000','43000','53000','paid','USD',11.28,$2,$2,'[{"quantity":1,"unit_price":"11.28","currency_id":"USD"}]'),
		($1,'MLM','remote','987655','33001','43001','53001','paid','USD',11.28,$2,$2,'[{"quantity":1,"unit_price":"11.28","currency_id":"USD"}]')`, store, created); err != nil {
		t.Fatal(err)
	}
	// Fail only the failure-accounting update for this fixture. Reservation
	// remains possible and the first official mock request reaches transport.
	const constraint = "test_billing_failure_persist_guard"
	if _, err := db.Exec(ctx, `ALTER TABLE app.meli_orders ADD CONSTRAINT `+constraint+
		` CHECK (store_id <> '`+store+`'::uuid OR expected_profit_billing_attempt->>'reason' IS DISTINCT FROM 'provider_read_failed')`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(cleanup, `ALTER TABLE app.meli_orders DROP CONSTRAINT `+constraint); err != nil {
			t.Errorf("remove test constraint: %v", err)
		}
	})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("seller_id") != "987654" {
			t.Error("next scope reached provider after persistence failure")
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	s.apiURL = server.URL
	stats := billingPassStats{}
	err := s.refreshBillingEstimatesPass(ctx, now, &stats)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || calls.Load() != 1 || stats.targets != 2 || billingPassResult(stats, err) != "persistence_failed" {
		t.Fatalf("pass did not stop on persistence failure: calls=%d stats=%+v err=%v", calls.Load(), stats, err)
	}
	var untouched bool
	if err := db.QueryRow(ctx, `SELECT expected_profit_billing_attempt IS NULL FROM app.meli_orders WHERE store_id=$1::uuid AND order_id='33001'`, store).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("later scope reserved after persistence failure: %t %v", untouched, err)
	}
}

func TestBillingCollectorStopsRelationsAfterProviderOutage(t *testing.T) {
	s, db, _, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	now := time.Date(2004, 2, 3, 12, 0, 0, 0, time.UTC)
	created := now.Add(-3 * time.Hour)
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
		(store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated,order_items)
		VALUES($1,'MLB','remote','987654','34000','44000','54000','paid','USD',11.28,$2,$2,'[{"quantity":1,"unit_price":"11.28","currency_id":"USD"}]'),
		($1,'MLB','remote','987654','34001','44001','54001','paid','USD',11.28,$2,$2,'[{"quantity":1,"unit_price":"11.28","currency_id":"USD"}]')`, store, created); err != nil {
		t.Fatal(err)
	}
	// Both previews were successfully persisted in a previous pass; only
	// relation reads remain. A provider outage must not reserve the second.
	if _, err := db.Exec(ctx, `UPDATE app.meli_orders o SET
		expected_profit_billing_attempt=jsonb_build_object('evidence',`+expectedProfitEvidence+`,
		'algorithm',3,'state','billing_read','billing_attempts',1,'relation_attempts',0,'retry_unix',0,
		'preview',jsonb_build_object('order_id',o.order_id,'available',true,'checked_at',$2::timestamptz))
		FROM app.meli_store_connections c WHERE c.id=o.store_id AND o.store_id=$1::uuid AND o.order_id IN ('34000','34001')`, store, created); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/marketplace/shipments/54000/costs" {
			t.Errorf("unexpected provider request: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	s.apiURL = server.URL
	// A short pass containing only saved previews must not reserve relations.
	short, stop := context.WithTimeout(ctx, 10*time.Second)
	shortStats := billingPassStats{}
	shortErr := s.refreshBillingEstimatesPass(short, now, &shortStats)
	stop()
	if shortErr != nil || shortStats.targets != 2 || calls.Load() != 0 || billingPassResult(shortStats, shortErr) != "deferred" {
		t.Fatalf("short pass made relation requests: stats=%+v calls=%d err=%v", shortStats, calls.Load(), shortErr)
	}
	var reserved int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_orders WHERE store_id=$1::uuid AND
		expected_profit_billing_attempt->>'relation_attempts'<>'0'`, store).Scan(&reserved); err != nil || reserved != 0 {
		t.Fatalf("short pass consumed relation attempts: %d %v", reserved, err)
	}
	stats := billingPassStats{}
	err := s.refreshBillingEstimatesPass(ctx, now, &stats)
	if !errors.Is(err, ListingPlatformError(http.StatusServiceUnavailable)) || calls.Load() != 1 ||
		stats.targets != 2 || billingPassResult(stats, err) != "unavailable" {
		t.Fatalf("relation outage did not stop pass: calls=%d stats=%+v err=%v", calls.Load(), stats, err)
	}
	var failed, untouched bool
	if err := db.QueryRow(ctx, `SELECT
		COALESCE(bool_or(order_id='34000' AND expected_profit_billing_attempt->>'relation_attempts'='1'
			AND expected_profit_billing_attempt->>'reason'='provider_read_failed'
			AND expected_profit_billing_attempt->>'state'='billing_read'
			AND expected_profit_billing_attempt->'preview' IS NOT NULL),false),
		COALESCE(bool_or(order_id='34001' AND expected_profit_billing_attempt->>'relation_attempts'='0'
			AND expected_profit_billing_attempt->>'retry_unix'='0'
			AND expected_profit_billing_attempt->>'state'='billing_read'
			AND expected_profit_billing_attempt->'preview' IS NOT NULL),false)
		FROM app.meli_orders WHERE store_id=$1::uuid AND order_id IN ('34000','34001')`, store).Scan(&failed, &untouched); err != nil || !failed || !untouched {
		t.Fatalf("relation attempt or preview lost: failed=%t untouched=%t err=%v", failed, untouched, err)
	}
}
