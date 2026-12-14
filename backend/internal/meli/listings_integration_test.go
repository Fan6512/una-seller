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

func TestPublishedListingsReadPagination(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := context.Background()
	var seller string
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE id=$1::uuid`, store).Scan(&seller); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings
		(store_id,site_id,logistic_type,listing_id,details)
		SELECT $1::uuid,'CBT','', 'CBT'||n,
			jsonb_build_object('id','CBT'||n,'seller_id',$2::text)
		FROM generate_series(1,21) n`, store, seller); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		offset, count int
		more          bool
	}{{0, 20, true}, {20, 1, false}} {
		page, err := s.ListPublished(ctx, owner, store, ListingScope{Site: "CBT"}, check.offset)
		if err != nil || len(page.Items) != check.count || page.HasMore != check.more {
			t.Fatalf("page offset=%d: items=%d more=%t err=%v", check.offset, len(page.Items), page.HasMore, err)
		}
		raw, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "next_offset") || strings.Contains(string(raw), "scan_required") {
			t.Fatalf("list page exposed a retired sync checkpoint: %s", raw)
		}
	}
}

func TestPublishedListingGETPlatformErrors(t *testing.T) {
	for _, code := range []int{401, 403, 429, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
			}))
			defer server.Close()
			s := Service{apiURL: server.URL, client: server.Client()}
			var item listingDetail
			var remote ListingPlatformError
			var timing listingGETTiming
			status, err := s.listingGET(context.Background(), "synthetic", "/detail", &item, &timing)
			if status != code || !errors.As(err, &remote) || int(remote) != code || timing.failedPhase != "http_status" {
				t.Fatalf("status=%d error=%v", status, err)
			}
		})
	}
}

func TestMergePartialListingPreservesExistingFields(t *testing.T) {
	previous := json.RawMessage(`{"price":15,"title":"Synthetic item","available_quantity":9,
		"tags":["dynamic_standard_price"],
		"pictures":[{"id":"p","secure_url":"https://example.invalid/p"}],
		"attributes":[{"id":"COLOR","value_name":"blue"}],
		"variations":[{"id":9007199254740993,"available_quantity":5,
			"attributes":[{"id":"SELLER_SKU","value_name":"variant-sku"}]}]}`)
	incoming := json.RawMessage(`{"price":null,"title":null,"available_quantity":0,"pictures":[],
		"attributes":null,"variations":[{"id":9007199254740993,"available_quantity":0,
			"attributes":[{"id":"SELLER_SKU","value_name":null}]}]}`)
	merged, err := mergePartialListing(previous, incoming)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(merged, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["tags"]) != `["dynamic_standard_price"]` ||
		string(fields["price"]) != "15" || string(fields["title"]) != `"Synthetic item"` ||
		string(fields["available_quantity"]) != "0" || string(fields["pictures"]) != "[]" ||
		!strings.Contains(string(fields["attributes"]), "blue") ||
		!strings.Contains(string(fields["variations"]), "variant-sku") ||
		!strings.Contains(string(fields["variations"]), "9007199254740993") ||
		!strings.Contains(string(fields["variations"]), `"available_quantity":0`) {
		t.Fatalf("partial update lost preserved fields or explicit zero/empty values: %s", merged)
	}
	cleared, err := mergePartialListing(previous, json.RawMessage(`{"tags":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cleared, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["tags"]) != "[]" {
		t.Fatalf("explicit empty tags did not clear the prior automation marker: %s", cleared)
	}
}

func TestPublishedDescriptionOnDemandIsScopedAndReadOnly(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := context.Background()
	_, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store)
	if err != nil {
		t.Fatal(err)
	}
	for _, listing := range []struct {
		id, body string
	}{
		{"MLB1", `{"id":"MLB1","seller_id":"987654","cbt_item_id":"CBT1"}`},
		{"MLB2", `{"id":"MLB2","seller_id":"987654"}`},
		{"MLB3", `{"id":"MLB3","seller_id":"987654","cbt_item_id":"CBT3"}`},
	} {
		_, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings
			(store_id,site_id,logistic_type,listing_id,details)
			VALUES ($1::uuid,'MLB','remote',$2,$3::jsonb)`,
			store, listing.id, listing.body)
		if err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected platform request method or credentials")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/marketplace/items/CBT1/description":
			if r.URL.Query().Get("site_id") != "MLB" || r.URL.Query().Get("logistic_type") != "remote" {
				t.Error("wrong description site scope")
			}
			fmt.Fprint(w, `{"plain_text":"Localized product description"}`)
		case "/items/MLB2/description":
			fmt.Fprint(w, `{"plain_text":"Fallback local item description"}`)
		case "/marketplace/items/CBT3/description":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected platform description path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	for _, check := range []struct {
		id, want string
	}{
		{"MLB1", "Localized product description"},
		{"MLB2", "Fallback local item description"},
	} {
		got, err := s.GetPublishedDescription(ctx, owner, store, scope, check.id)
		if err != nil || got != check.want {
			t.Fatalf("read %s: got %q err %v", check.id, got, err)
		}
	}
	before := calls.Load()
	if _, err := s.GetPublishedDescription(ctx, "00000000-0000-4000-8000-000000000001", store, scope, "MLB1"); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("wrong owner: %v", err)
	}
	if _, err := s.GetPublishedDescription(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "fulfillment"}, "MLB1"); !errors.Is(err, ErrSiteNotAuthorized) {
		t.Fatalf("wrong site logistics: %v", err)
	}
	if _, err := s.GetPublishedDescription(ctx, owner, store, scope, "MLB999"); !errors.Is(err, ErrListingDescriptionMissing) {
		t.Fatalf("unowned or missing listing: %v", err)
	}
	if _, err := s.GetPublishedDescription(ctx, owner, store, scope, "../foo"); !errors.Is(err, ErrListingResponse) {
		t.Fatalf("invalid listing id: %v", err)
	}
	if calls.Load() != before {
		t.Fatal("unauthorized or invalid reads reached the platform")
	}
	var platform ListingPlatformError
	if _, err := s.GetPublishedDescription(ctx, owner, store, scope, "MLB3"); !errors.As(err, &platform) || int(platform) != http.StatusNotFound {
		t.Fatalf("platform 404 not surfaced: %v", err)
	}
}
