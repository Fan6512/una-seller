package meli

import (
	"context"

	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Test-only local item wire contract. No runtime transport or Family support.
// https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/sync-and-modify-listings-gs
// https://global-selling.mercadolibre.com/devsite/messaging-after-sale-global-selling/global-listing
func TestLocalNetProceedsReconciliation(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
 VALUES ($1,'MLB','remote','MLB1','{"id":"MLB1","seller_id":"987654","cbt_item_id":"CBT1"}')`, store); err != nil {
		t.Fatal(err)
	}
	var parent string
	if err := db.QueryRow(ctx, "SELECT seller_id FROM app.meli_store_connections WHERE id=$1", store).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		automated bool
		amount    int
		want      string
		writes    int32
	}{
		{"protected", true, 45, "hold", 0}, {"paused", false, 45, "hold", 0}, {"wrong_seller", false, 45, "hold", 0}, {"revoked", false, 45, "hold", 0}, {"changed_authorization", false, 45, "pending_verify", 1}, {"unchanged", false, 40, "pending_verify", 1}, {"matched", false, 45, "verified", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /users/me":
					fmt.Fprintf(w, `{"id":%s,"site_id":"CBT","status":{"sell":{"allow":true}}}`, parent)
				case "GET /users/" + parent:
					fmt.Fprint(w, `{"tags":["user_product_seller"]}`)
				case "GET /marketplace/users/" + parent:
					fmt.Fprintf(w, `{"user_id":%s,"site_id":"CBT","marketplaces":[{"user_id":987654,"site_id":"MLB","logistic_type":"remote","business_model":"CBT CN International Drop Shipping","pricing_model":"net_proceeds","user_product":true}]}`, parent)
				case "GET /marketplace/items/MLB1/prices/automate":
					if tc.automated {
						fmt.Fprint(w, `{"item_id":"MLB1","status":"ACTIVE","item_rule":{"rule_id":"INT_EXT"},"min_price":10,"max_price":50}`)
						return
					}
					w.WriteHeader(404)
					fmt.Fprint(w, `{"error":"automation_not_found"}`)
				case "PUT /global/items/MLB1":
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != `{"net_proceeds":45}` || writes.Add(1) != 1 {
						t.Error("unexpected update or duplicate PUT")
					}
					if tc.name == "changed_authorization" {
						if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET access_token_expires_at=access_token_expires_at+interval '1 minute' WHERE id=$1", store); err != nil {
							t.Error(err)
						}
					}
					fmt.Fprint(w, "{}")
				case "GET /marketplace/items/MLB1":
					if r.Header.Get("x-format-new") != "true" {
						t.Error("missing new format")
					}
					status, seller := "active", 987654
					if tc.name == "paused" {
						status = "paused"
					}
					if tc.name == "wrong_seller" {
						seller++
					}
					if tc.name == "revoked" {
						if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET read_only_protection=true WHERE id=$1", store); err != nil {
							t.Error(err)
						}
					}
					amount := 40
					if writes.Load() > 0 {
						amount = tc.amount
					}
					fmt.Fprintf(w, `{"id":"MLB1","site_id":"MLB","seller_id":%d,"status":%q,"tags":["net_proceeds_prices"],"net_proceeds":{"amount":%d,"currency_id":"USD"}}`, seller, status, amount)
				default:
					t.Error("unexpected route")
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			if tc.name == "revoked" {
				defer func() {
					if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET read_only_protection=false WHERE id=$1", store); err != nil {
						t.Fatal(err)
					}
				}()
			}
			s.apiURL = server.URL
			s.client = server.Client()
			read := func() (proceedsObservation, error) {
				return s.observeLocalProceeds(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, "MLB1")
			}
			exercise := func() string {
				before, err := read()
				if err != nil || before.amount != "40" {
					return "hold"
				}
				// Only this synthetic fixture supplies the explicit local update contract.
				req, err := http.NewRequestWithContext(ctx, "PUT", server.URL+"/global/items/MLB1", strings.NewReader(`{"net_proceeds":45}`))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				res, err := server.Client().Do(req)
				if err != nil {
					return "pending_verify"
				}
				defer res.Body.Close()
				after, err := read()
				if res.StatusCode != 200 || err != nil || !before.verifies(after, "45.00") {
					return "pending_verify"
				}
				return "verified"
			}
			if got := exercise(); got != tc.want || writes.Load() != tc.writes {
				t.Fatalf("state %s, PUT count %d", got, writes.Load())
			}
		})
	}
}
