package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestListingDetailRetainsDynamicPriceAutomationTag(t *testing.T) {
	var item listingDetail
	if err := json.Unmarshal([]byte(`{"id":"MLB1","site_id":"MLB","seller_id":987654,"tags":["dynamic_standard_price"]}`), &item); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["tags"]) != `["dynamic_standard_price"]` {
		t.Fatalf("platform automation tag was not persisted: %s", raw)
	}

	merged, err := mergePartialListing(raw, json.RawMessage(`{"price":12}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(merged), "dynamic_standard_price") {
		t.Fatalf("partial detail refresh discarded the automation tag: %s", merged)
	}
	cleared, err := mergePartialListing(raw, json.RawMessage(`{"tags":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cleared, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["tags"]) != "[]" {
		t.Fatalf("explicit empty tags did not clear the stale marker: %s", cleared)
	}
}

func TestGetPublishedPriceAutomationUsesOnlyDocumented404Outcomes(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := context.Background()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"MLB1", "MLB2", "MLB3", "MLB4"} {
		if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings
			(store_id,site_id,logistic_type,listing_id,details)
			VALUES ($1::uuid,'MLB','remote',$2,jsonb_build_object('id',$2::text,'seller_id','987654','cbt_item_id','CBT1'))`,
			store, id); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Errorf("unexpected request method or credentials: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/marketplace/items/MLB1/prices/automate":
			fmt.Fprint(w, `{"item_id":"MLB1","status":"ACTIVE","item_rule":{"rule_id":"INT_EXT"},"min_price":10,"max_price":20}`)
		case "/marketplace/items/MLB2/prices/automate":
			fmt.Fprint(w, `{"item_id":"MLB2","status":"INACTIVE","item_rule":{"rule_id":"INT"},"min_price":8,"max_price":18}`)
		case "/marketplace/items/MLB3/prices/automate":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"automation_not_found"}`)
		case "/marketplace/items/MLB4/prices/automate":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"item_not_found"}`)
		default:
			t.Errorf("unexpected automation path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"item_not_found"}`)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = server.Client()

	for _, check := range []struct {
		id, state, status string
	}{
		{"MLB1", "protected", "ACTIVE"},
		{"MLB2", "protected", "INACTIVE"},
		{"MLB3", "inactive", ""},
		{"MLB4", "not_applicable", ""},
	} {
		got, err := s.GetPublishedPriceAutomation(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, check.id)
		if err != nil || got.State != check.state || got.ItemID != check.id || got.CheckedAt.IsZero() {
			t.Fatalf("%s: result=%+v err=%v", check.id, got, err)
		}
		if check.status != "" && (got.Automation == nil || got.Automation.Status != check.status) {
			t.Fatalf("%s: automation=%+v, want status %s", check.id, got.Automation, check.status)
		}
		if check.status == "" && got.Automation != nil {
			t.Fatalf("%s: unexpected automation payload: %+v", check.id, got.Automation)
		}
	}

	if _, err := s.GetPublishedPriceAutomation(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, "MLB999"); !errors.Is(err, ErrListingPriceAutomationListingMissing) {
		t.Fatalf("uncached listing must not reach platform: %v", err)
	}
	if _, err := s.GetPublishedPriceAutomation(ctx, "00000000-0000-4000-8000-000000000001", store,
		ListingScope{Site: "MLB", Logistic: "remote"}, "MLB1"); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("cross-owner lookup was permitted: %v", err)
	}
	if _, err := s.GetPublishedPriceAutomation(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, "../bad"); !errors.Is(err, ErrListingResponse) {
		t.Fatalf("invalid listing id was accepted: %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("unauthorized or missing listing reached the platform: calls=%d", calls.Load())
	}
}

func TestListingPriceAutomationUnknown404RemainsPlatformError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":"not_found"}`)
	}))
	defer server.Close()
	s := Service{apiURL: server.URL, client: server.Client()}
	var result ListingPriceAutomation
	_, err := s.listingGET(context.Background(), "synthetic", "/marketplace/items/MLB1/prices/automate", &result, nil)
	var platform ListingPlatformError
	if !errors.As(err, &platform) || int(platform) != http.StatusNotFound {
		t.Fatalf("unrecognized 404 was treated as a safe no-automation result: %v", err)
	}
}
