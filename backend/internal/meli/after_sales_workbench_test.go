package meli

import (
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestAfterSalesWorkbenchExactProductProjectionPostgres(t *testing.T) {
	c := newNotificationCase(t, http.NotFound)
	ctx := t.Context()
	seedMessageOrder(t, c, "MLB", "700")
	_, err := c.db.Exec(ctx, `UPDATE app.meli_orders SET shipment_id='800',order_items='[{"item_id":"MLB100","title":"fixture item","image_url":"https://http2.mlstatic.com/fixture.jpg"}]'::jsonb,
 billing_snapshot='{"shipment_id":"800","preview":{"order_id":"700","available":true,"payments":[{"payment_id":"900"}]}}'::jsonb WHERE store_id=$1 AND order_id='700'`, c.store)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
 VALUES($1,'MLB','remote','MLB100','{"id":"MLB100","site_id":"MLB","seller_id":"987654","cbt_item_id":"CBT100","title":"verified title","secure_thumbnail":"https://http2.mlstatic.com/thumb.jpg"}')`, c.store)
	if err != nil {
		t.Fatal(err)
	}
	targets := []afterSalesProductTarget{
		{0, c.store, "MLB", c.parent, "987654", "order", "700"},
		{1, c.store, "MLB", c.parent, "987654", "pack", "700"},
		{2, c.store, "MLB", c.parent, "987654", "shipment", "800"},
		{3, c.store, "MLB", c.parent, "987654", "payment", "900"},
		{4, c.store, "MLB", c.parent, "987654", "listing", "CBT100"},
		{5, c.store, "MLB", c.parent, "987655", "order", "700"},
		{6, c.store, "MLB", c.parent, "987654", "", "700"},
	}
	result, err := c.service.afterSalesProducts(ctx, c.owner, targets)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		p := result[i]
		if p.OrderID != "700" || p.ItemID != "MLB100" || p.Title != "fixture item" || p.Thumbnail != "https://http2.mlstatic.com/fixture.jpg" {
			t.Fatalf("scope %d lost exact local projection: %+v", i, p)
		}
	}
	if p := result[4]; p.OrderID != "" || p.ItemID != "CBT100" || p.Title != "verified title" || p.Thumbnail != "https://http2.mlstatic.com/thumb.jpg" {
		t.Fatalf("question incorrectly attached to order or lost exact CBT listing: %+v", p)
	}
	if result[5].ItemID != "" || result[6].ItemID != "" {
		t.Fatal("wrong seller/unknown relation was attached to a product")
	}
	foreign, err := c.service.afterSalesProducts(ctx, "9f25a96b-321b-411b-bc4a-99fa9c65bf42", targets)
	if err != nil || len(foreign) != 0 {
		t.Fatal("cross owner projection leaked", err)
	}
	_, err = c.db.Exec(ctx, `UPDATE app.meli_orders SET order_items=order_items||'[{"item_id":"MLB200","title":"other"}]'::jsonb WHERE store_id=$1 AND order_id='700'`, c.store)
	if err != nil {
		t.Fatal(err)
	}
	result, err = c.service.afterSalesProducts(ctx, c.owner, targets)
	if err != nil || result[0].OrderID != "700" || result[0].ItemID != "" || result[0].Thumbnail != "" {
		t.Fatal("multi-product order guessed arbitrary thumbnail", err, result[0])
	}
	// A second scope for a shared relation must not project one matching order.
	_, err = c.db.Exec(ctx, `INSERT INTO app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated,billing_snapshot)
 VALUES($1,'MLM','remote','987655','700','700','800','paid','USD',1,now(),now(),'{"shipment_id":"800","preview":{"order_id":"700","available":true,"payments":[{"payment_id":"900"}]}}')`, c.store)
	if err != nil {
		t.Fatal(err)
	}
	changed := targets[0]
	changed.Index, changed.Parent = 7, "99999"
	result, err = c.service.afterSalesProducts(ctx, c.owner, append(targets, changed))
	if err != nil || result[0].OrderID != "" || result[1].OrderID != "" || result[2].OrderID != "" || result[3].OrderID != "" || result[7].OrderID != "" {
		t.Fatal("ambiguous cross-scope relation or historical parent projected", result, err)
	}
	if len(c.calls()) != 0 {
		t.Fatal("local product projection contacted platform")
	}
}

func TestDiscoverAfterSalesUnreadExactStoreOnlyPostgres(t *testing.T) {
	var empty atomic.Bool
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/messages/unread" || r.URL.Query().Get("tag") != "post_sale" {
			t.Error("discovery dispatched outside unread index")
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		if empty.Load() {
			fmt.Fprint(w, `{"userId":0,"results":[]}`)
		} else {
			fmt.Fprint(w, `{"userId":0,"results":[{"resource":"/packs/700","count":3},{"resource":"/packs/799","count":5}]}`)
		}
	})
	ctx := t.Context()
	seedMessageOrder(t, c, "MLB", "700")
	c.service.cfg.AfterSalesExplicitOpenEnabled = true
	if _, err := c.service.DiscoverAfterSalesUnread(ctx, "9f25a96b-321b-411b-bc4a-99fa9c65bf42", c.store); !errors.Is(err, ErrStoreNotFound) || len(c.calls()) != 0 {
		t.Fatal("foreign owner did not fail before provider read", err)
	}
	resolved, err := c.service.ResolveAfterSalesOrderConversation(ctx, c.owner, c.store, "700")
	if err != nil || resolved.Pack != "700" || resolved.Seller != "987654" || resolved.Site != "MLB" || len(c.calls()) != 0 {
		t.Fatal("exact order resolution should be local only", resolved, err)
	}
	status, err := c.service.DiscoverAfterSalesUnread(ctx, c.owner, c.store)
	if err != nil || status != "observed" {
		t.Fatal(status, err)
	}
	empty.Store(true)
	status, err = c.service.DiscoverAfterSalesUnread(ctx, c.owner, c.store)
	if err != nil || status != "empty" {
		t.Fatal(status, err)
	}
	page, err := c.service.ListAfterSales(ctx, c.owner, c.store, "", "message", "", 50, "")
	if err != nil || len(page.Items) != 0 || len(page.UnreadHints) != 1 || page.UnreadHints[0].PackID != "700" || len(c.calls()) != 2 {
		t.Fatal("discovery changed read state, exposed unmatched pack or fetched message body", page, err)
	}
}

func TestAfterSalesClaimEvidenceExactReasonAndReputationPostgres(t *testing.T) {
	var invalid, drift, wrongRelated, missingFilter atomic.Bool
	var c notificationCase
	c = newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected platform write")
		}
		switch r.URL.Path {
		case "/marketplace/v2/claims/123":
			related := 700
			if wrongRelated.Load() {
				related = 701
			}
			fmt.Fprintf(w, `{"id":123,"resource_id":%d,"resource":"order","status":"opened","stage":"dispute","type":"mediations","reason_id":"PDD9939","site_id":"MLB","last_updated":"2026-11-21T00:00:00Z","players":[{"role":"respondent","user_id":987654,"available_actions":[]},{"role":"complainant","user_id":111}]}`, related)
			if drift.Load() {
				if _, err := c.db.Exec(t.Context(), `UPDATE app.meli_store_connections SET access_token_expires_at=access_token_expires_at+interval '1 second' WHERE id=$1`, c.store); err != nil {
					t.Error(err)
				}
			}
		case "/marketplace/v2/claims/123/affects-reputation":
			if invalid.Load() {
				fmt.Fprint(w, `{"affects_reputation":"unexpected","has_incentive":true,"due_date":null}`)
			} else {
				fmt.Fprint(w, `{"affects_reputation":"affected","has_incentive":true,"due_date":null}`)
			}
		case "/marketplace/v2/claims/reasons/PDD9939":
			if invalid.Load() {
				fmt.Fprint(w, `{"id":"PDD9939","detail":"different site","filter":{"site_id":["MLM"]}}`)
			} else if missingFilter.Load() {
				fmt.Fprint(w, `{"id":"PDD9939","detail":"scope unverified"}`)
			} else {
				fmt.Fprint(w, `{"id":"PDD9939","detail":"Descripción oficial","filter":{"site_id":["MLB"]}}`)
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	ctx := t.Context()
	c.service.cfg.AfterSalesClaimMessagesEnabled = true
	_, err := c.db.Exec(ctx, `INSERT INTO app.meli_claim_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,claim_id,resource_type,related_id,status,stage,claim_type,reason_code,last_updated,checked_at)
 VALUES($1,$2,$3,'987654','MLB','123','order','700','opened','dispute','mediations','PDD9939',now(),now())`, c.store, c.owner, c.parent)
	if err != nil {
		t.Fatal(err)
	}
	target := AfterSalesTarget{Store: c.store, Site: "MLB", Seller: "987654", Resource: "123"}
	proof, err := c.service.ReadAfterSalesClaimEvidence(ctx, c.owner, target)
	if err != nil || proof.Reputation != "affected" || proof.ReasonDetail != "Descripción oficial" || proof.HasIncentive == nil || !*proof.HasIncentive {
		t.Fatal("valid affected status and independent incentive/official reason lost", proof, err)
	}
	invalid.Store(true)
	proof, err = c.service.ReadAfterSalesClaimEvidence(ctx, c.owner, target)
	if err != nil || proof.Reputation != "" || proof.ReasonDetail != "" {
		t.Fatal("unknown status or wrong-site reason became authoritative", proof, err)
	}
	if len(c.calls()) != 6 {
		t.Fatal("unbounded metadata reads")
	}
	invalid.Store(false)
	missingFilter.Store(true)
	proof, err = c.service.ReadAfterSalesClaimEvidence(ctx, c.owner, target)
	if err != nil || proof.ReasonDetail != "" || proof.Reputation != "affected" {
		t.Fatal("missing reason scope must not erase independent reputation", proof, err)
	}
	wrongRelated.Store(true)
	if _, err := c.service.ReadAfterSalesClaimEvidence(ctx, c.owner, target); err == nil || len(c.calls()) != 10 {
		t.Fatal("changed related resource must stop subsequent metadata GETs", err)
	}
	wrongRelated.Store(false)
	drift.Store(true)
	if _, err := c.service.ReadAfterSalesClaimEvidence(ctx, c.owner, target); err == nil || len(c.calls()) != 11 {
		t.Fatal("authorization drift must prevent every subsequent metadata GET", err, c.calls())
	}
}
