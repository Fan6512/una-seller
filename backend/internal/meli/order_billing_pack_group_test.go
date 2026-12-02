package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPackGroupCharges(t *testing.T) {
	if got := packGroupSnapshotError(ErrStoreNotFound); !errors.Is(got, ErrOrderAuthorizationChanged) {
		t.Fatalf("missing store not treated as authorization change: %v", got)
	}
	if got := packGroupSnapshotError(context.DeadlineExceeded); !errors.Is(got, ErrBillingPackGroupSnapshotUnavailable) ||
		!errors.Is(got, context.DeadlineExceeded) || errors.Is(got, ErrOrderAuthorizationChanged) {
		t.Fatalf("snapshot outage lost its cause or was mislabeled: %v", got)
	}
	commission := BillingCharge{DetailID: "70001", Type: "CHARGE", Subtype: "CVMPI", Currency: "USD", Amount: "1.00", DebitedFromOperation: "YES", SalesRefs: []BillingSaleRef{{OrderID: "10001", OperationID: "90001"}}}
	shipping := BillingCharge{DetailID: "70002", Type: "CHARGE", Subtype: "CCSI", Currency: "USD", Amount: "7.00", ShipmentID: "80001", PackID: "20001", SalesRefs: []BillingSaleRef{{OrderID: "10001", OperationID: "90001"}, {OrderID: "10002", OperationID: "90002"}}}
	local := []packGroupLocal{{id: "10001", pack: "20001", shipment: "80001", seller: "987654", billing: BillingOrderPreview{Charges: []BillingCharge{commission, shipping}}}, {id: "10002", pack: "20001", shipment: "80001", seller: "987654", billing: BillingOrderPreview{Charges: []BillingCharge{shipping}}}}
	got, counts, err := packGroupCharges(local, map[string]bool{"10001": true, "10002": true})
	if err != nil || len(got) != 2 || counts["order_scoped"] != 1 || counts["shared_multi_order"] != 1 {
		t.Fatalf("unexpected attribution: %+v %+v %v", got, counts, err)
	}
	if got[1].Order != "" || got[1].Amount != "7.00" {
		t.Fatal("shipping allocated to an order")
	}
	// sales_info order is not semantically significant for a repeated detail.
	reversed := shipping
	reversed.SalesRefs = []BillingSaleRef{shipping.SalesRefs[1], shipping.SalesRefs[0]}
	local[0].billing.Charges = []BillingCharge{commission, shipping}
	local[1].billing.Charges = []BillingCharge{reversed}
	if _, counts, err := packGroupCharges(local, map[string]bool{"10001": true, "10002": true}); err != nil || counts["shared_multi_order"] != 1 {
		t.Fatalf("reordered sales refs treated as conflicting detail: %+v %v", counts, err)
	}
	// Even a shipping detail with only one sales ref does not become order scoped.
	local[0].billing.Charges[1].SalesRefs = shipping.SalesRefs[:1]
	local[1].billing.Charges = nil
	got, counts, err = packGroupCharges(local, map[string]bool{"10001": true})
	if err != nil || counts["shipment_scoped"] != 1 || got[1].Order != "" {
		t.Fatal("CCSI treated as per-order debit")
	}
	for _, shipment := range []string{"", "80002"} {
		local[0].billing.Charges[1].ShipmentID = shipment
		got, counts, err = packGroupCharges(local, map[string]bool{"10001": true})
		if err != nil || counts["order_scoped"] != 1 || counts["unknown_scope"] != 1 || got[1].Order != "" {
			t.Fatalf("CCSI without valid shipment became order scoped: %+v %+v %v", got, counts, err)
		}
	}
	local[1].billing.Charges = []BillingCharge{commission}
	local[1].billing.Charges[0].Amount = "2.00"
	if _, _, err = packGroupCharges(local, nil); err == nil {
		t.Fatal("conflicting detail accepted")
	}
	other := commission
	other.DetailID = "70003"
	other.SalesRefs = []BillingSaleRef{{OrderID: "10002", OperationID: "90001"}}
	local[0].billing.Charges = []BillingCharge{commission}
	local[1].billing.Charges = []BillingCharge{other}
	got, counts, err = packGroupCharges(local, map[string]bool{"10001": true, "10002": true})
	if err != nil || counts["order_scoped"] != 0 || counts["unknown_scope"] != 2 || got[0].UniqueOrderOperation || got[1].UniqueOrderOperation {
		t.Fatal("operation reused across orders accepted")
	}
	outside := commission
	outside.DetailID = "70004"
	outside.SalesRefs = []BillingSaleRef{{OrderID: "10001", OperationID: "90001"}, {OrderID: "10003", OperationID: "90003"}}
	local[0].billing.Charges, local[1].billing.Charges = []BillingCharge{outside}, nil
	got, counts, err = packGroupCharges(local, map[string]bool{"10001": true, "10002": true})
	if err != nil || counts["shared_multi_order"] != 0 || counts["unknown_scope"] != 1 {
		t.Fatalf("out-of-group references classified as shared: %+v %v", counts, err)
	}
	notDebited := commission
	notDebited.DetailID, notDebited.DebitedFromOperation = "70005", "NO"
	local[0].billing.Charges, local[1].billing.Charges = []BillingCharge{notDebited}, nil
	got, counts, err = packGroupCharges(local, map[string]bool{"10001": true})
	if err != nil || counts["order_scoped"] != 0 || counts["unknown_scope"] != 1 {
		t.Fatalf("non-debited charge classified as order scoped: %+v %v", counts, err)
	}
}

func TestPackGroupMembership(t *testing.T) {
	local := []packGroupLocal{{id: "10001", pack: "20001", seller: "987654"}, {id: "10002", pack: "20002", seller: "987654"}}
	members := []packGroupMember{{Order: "10001", Pack: "20001", Seller: "987654", Quantity: "1"}, {Order: "10002", Pack: "20002", Seller: "987654", Quantity: "2"}}
	r, ok := packGroupMembership(200, members, local, "987654")
	if !ok || r.Orders != 2 || r.Packs != 2 || r.SameSellerOrders != 2 {
		t.Fatalf("complete multi-pack membership rejected: %+v", r)
	}
	for _, code := range []int{204, 401, 403, 404, 429, 500} {
		if r, ok := packGroupMembership(code, members, local, "987654"); ok || r.Matches {
			t.Fatalf("%d promoted to complete", code)
		}
	}
	for _, bad := range [][]packGroupMember{members[:1], append(members, members[0]), {{Order: "10001", Pack: "20001", Seller: "987654", Quantity: "0"}}, {{Order: "10001", Pack: "20001", Seller: "999999", Quantity: "1"}}} {
		if _, ok := packGroupMembership(200, bad, local, "987654"); ok {
			t.Fatal("mismatch accepted")
		}
	}
}

func TestPackGroupProbeReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name      string
		count     int
		otherPack bool
		code      int
	}{
		{"single", 1, false, 200}, {"shared", 2, false, 200}, {"multi_pack", 2, true, 200}, {"partial_cache", 2, false, 200}, {"stale_cache", 1, false, 200}, {"pack_500", 1, false, 200}, {"bonus", 1, false, 200}, {"refund", 1, false, 200}, {"order_401", 1, false, 200}, {"auth_changed", 1, false, 200}, {"group_changed", 1, false, 200}, {"request_busy", 1, false, 200}, {"shared_coordination", 1, false, 200},
		{"shipment_401", 2, false, 401}, {"shipment_403", 2, false, 403}, {"shipment_204", 2, false, 204}, {"shipment_429", 2, false, 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db, owner, store := setupRefreshTest(t)
			ctx := context.Background()
			if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour' WHERE id=$1`, store); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= tc.count; i++ {
				pack := "20001"
				if tc.otherPack && i == 2 {
					pack = "20002"
				}
				if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders (store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated) VALUES($1,'MLB','remote','987654',$2,$3,'80001','paid','USD',10,now(),now())`, store, fmt.Sprint(10000+i), pack); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "partial_cache" {
				if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET billing_snapshot=jsonb_build_object('shipment_id','80001','preview',jsonb_build_object('order_id','10001','available',true,'checked_at',now(),'charges','[]'::jsonb)) WHERE store_id=$1 AND order_id='10001'`, store); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "stale_cache" {
				if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET billing_snapshot=jsonb_build_object('shipment_id','80001','preview',jsonb_build_object('order_id','10001','available',true,'checked_at',last_updated-interval '1 hour','charges','[]'::jsonb)) WHERE store_id=$1 AND order_id='10001'`, store); err != nil {
					t.Fatal(err)
				}
			}
			var before string
			if err := db.QueryRow(ctx, `SELECT row_to_json(c)::text FROM app.meli_store_connections c WHERE id=$1`, store).Scan(&before); err != nil {
				t.Fatal(err)
			}
			calls := map[string]int{}
			packCount := tc.count
			if tc.otherPack {
				packCount = 1
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls[r.URL.Path]++
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
					t.Error("unexpected auth or write request")
					w.WriteHeader(403)
					return
				}
				switch {
				case r.URL.Path == "/marketplace/orders/pack/20001":
					if tc.name == "pack_500" {
						w.WriteHeader(500)
						return
					}
					if tc.name == "auth_changed" {
						if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()-interval '1 hour' WHERE id=$1`, store); err != nil {
							t.Error("fixture authorization update failed")
						}
					}
					if tc.name == "group_changed" {
						if _, err := db.Exec(ctx, `UPDATE app.meli_orders SET last_updated=last_updated+interval '1 second' WHERE store_id=$1 AND order_id='10001'`, store); err != nil {
							t.Error("fixture order update failed")
						}
					}
					fmt.Fprint(w, `{"id":20001,"shipment":{"id":80001},"orders":[{"id":10001}`)
					if packCount == 2 {
						fmt.Fprint(w, `,{"id":10002}`)
					}
					fmt.Fprint(w, `],"family_pack_id":20003,"status":"paid","status_detail":{"code":"synthetic"}}`)
				case strings.HasPrefix(r.URL.Path, "/orders/"):
					if r.Header.Get("X-New-Domain") != "true" {
						t.Error("missing order relationship header")
					}
					if tc.name == "order_401" {
						w.WriteHeader(401)
						return
					}
					fmt.Fprint(w, `[{"id":80002,"type":"return"},{"id":80001,"type":"forward"}]`)
				case r.URL.Path == "/shipments/80001/orders":
					if r.Header.Get("X-New-Domain") != "true" {
						t.Error("missing complete membership header")
					}
					w.WriteHeader(tc.code)
					if tc.code != 200 {
						return
					}
					fmt.Fprint(w, `[{"order_id":"10001","pack_id":"20001","seller_id":987654,"requested_quantity":1}`)
					if tc.count == 2 {
						pack := "20001"
						if tc.otherPack {
							pack = "20002"
						}
						fmt.Fprintf(w, `,{"order_id":"10002","pack_id":"%s","seller_id":987654,"requested_quantity":1}`, pack)
					}
					fmt.Fprint(w, `]`)
				case r.URL.Path == "/marketplace/shipments/80001/costs":
					if r.Header.Get("x-format-new") != "true" {
						t.Error("missing costs header")
					}
					fmt.Fprint(w, `{"currency_id":"USD","senders":[{"user_id":987654,"cost":7.00,"discounts":[{"rate":0.1,"promoted_amount":1}],"compensations":[{"amount":0}]}],"receiver":{"cost_details":[{"sender_id":987654,"amount":2}]}}`)
				case r.URL.Path == "/billing/integration/group/ML/order/details":
					start := 1
					want := "10001"
					if packCount == 2 {
						want += ",10002"
					}
					if tc.name == "partial_cache" {
						want = "10002"
						start = 2
					}
					if r.URL.Query().Get("order_ids") != want {
						t.Error("Billing not batched")
					}
					fmt.Fprint(w, `{"results":[`)
					for i := start; i <= packCount; i++ {
						if i > start {
							fmt.Fprint(w, `,`)
						}
						chargeType := "CHARGE"
						if tc.name == "bonus" {
							chargeType = "BONUS"
						} else if tc.name == "refund" {
							chargeType = "REFUND"
						}
						fmt.Fprintf(w, `{"order_id":%d,"payment_info":[],"details":[{"charge_info":{"detail_id":%d,"detail_type":"%s","detail_sub_type":"CVMPI","detail_amount":1,"debited_from_operation":"YES"},"currency_info":{"currency_id":"USD"},"sales_info":[{"order_id":%d,"operation_id":%d}]}]}`, 10000+i, 70000+i, chargeType, 10000+i, 90000+i)
					}
					fmt.Fprint(w, `]}`)
				default:
					t.Errorf("unexpected path: %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			s.apiURL = server.URL
			if _, err := s.ProbeBillingPackGroup(ctx, "00000000-0000-4000-8000-000000000099", store, OrderScope{Site: "MLB", Logistic: "remote"}, "20001"); err == nil || len(calls) != 0 {
				t.Fatal("foreign owner reached provider")
			}
			if tc.name == "request_busy" {
				s.orderRequests.Lock()
			}
			if tc.name == "shared_coordination" {
				s.sharedOrderCoordination = true
			}
			report, err := s.ProbeBillingPackGroup(ctx, owner, store, OrderScope{Site: "MLB", Logistic: "remote"}, "20001")
			if tc.name == "request_busy" {
				s.orderRequests.Unlock()
				if !errors.Is(err, ErrOrderBusy) || len(calls) != 0 || !strings.Contains(strings.Join(report.Blockers, ","), "request_busy_stop") {
					t.Fatalf("request contention did not stop immediately: %+v %v %+v", report, err, calls)
				}
				return
			}
			if tc.name == "shared_coordination" {
				if !errors.Is(err, ErrBillingPackGroupSharedCoordinationEnabled) || len(calls) != 0 {
					t.Fatalf("shared coordinator entered write-capable request path: %v %+v", err, calls)
				}
				return
			}
			if tc.name == "auth_changed" || tc.name == "group_changed" {
				if !errors.Is(err, ErrOrderAuthorizationChanged) || report.NetComputable || len(report.Charges) != 0 {
					t.Fatalf("changed evidence accepted: %+v %v", report, err)
				}
				if tc.name == "auth_changed" && len(calls) != 1 {
					t.Fatalf("provider requests continued after authorization changed: %+v", calls)
				}
				return
			}
			if tc.code == 429 {
				if !errors.Is(err, ErrBillingPackGroupRateLimited) {
					t.Fatalf("partial rate-limited report reported success: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if report.PackMatches != (tc.name != "pack_500") || len(report.Shipments) != 1 || report.Shipments[0].Matches != (tc.code == 200) || report.NetComputable {
				t.Fatalf("invalid report: %+v", report)
			}
			if tc.code == 429 {
				if len(calls) != packCount+2 {
					t.Fatalf("requests continued after 429: %+v", calls)
				}
			} else {
				fetched := packCount
				if tc.name == "partial_cache" {
					fetched--
					if report.CachedBilling != 1 {
						t.Fatal("cache not reused")
					}
				}
				wantScoped := 0
				if tc.code == 200 && tc.name != "order_401" && tc.name != "pack_500" && !tc.otherPack {
					wantScoped = fetched
				}
				if report.ScopeCounts["order_scoped"] != wantScoped {
					t.Fatalf("unexpected order-scoped charges: %+v", report.ScopeCounts)
				}
				if tc.name == "stale_cache" && (report.CachedBilling != 0 || report.FetchedBilling != 1) {
					t.Fatalf("stale snapshot reused: %+v", report)
				}
				if tc.otherPack {
					if report.ScopeCounts["unknown_scope"] != fetched || !strings.Contains(strings.Join(report.Blockers, ","), "cross_pack_operation_scope_incomplete") {
						t.Fatalf("cross-Pack operation incorrectly attributed: %+v", report)
					}
					for _, charge := range report.Charges {
						if charge.UniqueOrderOperation || charge.Order != "" {
							t.Fatal("cross-Pack operation promoted without full Billing evidence")
						}
					}
				}
				if tc.name == "pack_500" && (!strings.Contains(strings.Join(report.Blockers, ","), "pack_response_unavailable") ||
					strings.Contains(strings.Join(report.Blockers, ","), "pack_membership_mismatch_or_unknown")) {
					t.Fatalf("provider failure mislabeled as membership mismatch: %+v", report)
				}
				if tc.name == "bonus" && !strings.Contains(strings.Join(report.Blockers, ","), "billing_adjustment_review") {
					t.Fatal("non-refund adjustment lost its review marker")
				}
				for _, charge := range report.Charges {
					if charge.Scope == "order_scoped" && charge.Order == "" {
						t.Fatal("order-scoped charge omitted its order identity")
					}
				}
				if calls["/marketplace/shipments/80001/costs"] != 1 || calls["/billing/integration/group/ML/order/details"] != 1 || report.FetchedBilling != fetched {
					t.Fatalf("duplicate/missing fetch: %+v", calls)
				}
				if report.Shipments[0].SellerCost != "7.00" || report.Shipments[0].SameSellerOrders != map[bool]int{true: tc.count, false: 0}[tc.code == 200] {
					t.Fatal("seller cost or members incorrect")
				}
			}
			for _, r := range report.Orders {
				wantForward, wantReturns := true, 1
				if tc.name == "order_401" {
					wantForward, wantReturns = false, 0
				}
				if r.ForwardMatches != wantForward || r.ReturnShipments != wantReturns || r.NetComputable || r.HasRefund != (tc.name == "refund") {
					t.Fatal("return shipment mixed into forward or shared net promoted")
				}
			}
			var after string
			var writes int
			if err := db.QueryRow(ctx, `SELECT row_to_json(c)::text FROM app.meli_store_connections c WHERE id=$1`, store).Scan(&after); err != nil || after != before {
				t.Fatal("connection was written")
			}
			wantWrites := 0
			if tc.name == "partial_cache" || tc.name == "stale_cache" {
				wantWrites = 1
			}
			if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_orders WHERE store_id=$1 AND (billing_snapshot IS NOT NULL OR expected_profit_billing_estimate IS NOT NULL OR expected_profit_confirmation IS NOT NULL)`, store).Scan(&writes); err != nil || writes != wantWrites {
				t.Fatal("financial data was written")
			}
			data, _ := json.Marshal(report)
			for _, id := range []string{owner, store, "10001", "20001", "80001", "987654", "synthetic_old_access", "synthetic"} {
				if strings.Contains(string(data), id) {
					t.Fatalf("identifier or provider field leaked: %s", id)
				}
			}
			inventory, err := InventoryBillingGroups(ctx, db)
			if err != nil || strings.Contains(string(inventory), owner) {
				t.Fatalf("inventory invalid: %v", err)
			}
			if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()-interval '1 hour' WHERE id=$1`, store); err != nil {
				t.Fatal(err)
			}
			total := fmt.Sprint(calls)
			if _, err := s.ProbeBillingPackGroup(ctx, owner, store, OrderScope{Site: "MLB", Logistic: "remote"}, "20001"); err == nil || fmt.Sprint(calls) != total {
				t.Fatal("expired authorization refreshed")
			}
			if tc.name == "single" {
				if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour',refresh_lock=gen_random_uuid(),refresh_lease_until=now()+interval '1 minute' WHERE id=$1`, store); err != nil {
					t.Fatal(err)
				}
				if _, err := s.ProbeBillingPackGroup(ctx, owner, store, OrderScope{Site: "MLB", Logistic: "remote"}, "20001"); !errors.Is(err, ErrReauthorizationRequired) || fmt.Sprint(calls) != total {
					t.Fatal("refresh-locked authorization reached provider")
				}
			}
		})
	}
}

func TestPackGroupEstimatePreview(t *testing.T) {
	e := qualifiedBillingEstimateFixture()
	net, ok := billingEstimatedNet(e, http.StatusUnauthorized, 1)
	if !ok {
		t.Fatal("estimate fixture rejected")
	}
	saved, err := newStoredBillingEstimate(*net, "current-evidence")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	o := packGroupLocal{id: e.OrderID, pack: e.PackID, shipment: e.ShipmentID}
	if got := packGroupEstimatePreview(raw, "current-evidence", e.Scope, o); got == nil || got.OrderID != o.id {
		t.Fatal("valid calculation evidence not reused")
	}
	if got := packGroupEstimatePreview(raw, "changed-evidence", e.Scope, o); got != nil {
		t.Fatal("stale calculation evidence reused")
	}
	saved.CalculationSHA256 = "invalid"
	raw, err = json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if got := packGroupEstimatePreview(raw, "current-evidence", e.Scope, o); got != nil {
		t.Fatal("invalid calculation digest reused")
	}
}

func TestPackGroupRejectsOver60(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour' WHERE id=$1`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders (store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated) SELECT $1,'MLB','remote','987654',n::text,'20001','80001','paid','USD',10,now(),now() FROM generate_series(10001,10061) n`, store); err != nil {
		t.Fatal(err)
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(500) }))
	defer server.Close()
	s.apiURL = server.URL
	if _, err := s.ProbeBillingPackGroup(ctx, owner, store, OrderScope{Site: "MLB", Logistic: "remote"}, "20001"); err == nil || calls != 0 {
		t.Fatal("over-60 group reached provider")
	}
}
