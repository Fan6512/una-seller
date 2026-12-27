package meli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublicationHistoryCacheProjection(t *testing.T) {
	// Auxiliary provider fields are narrowed on the existing listing decoder;
	// malformed fields and unrelated values do not become cached evidence.
	for _, tc := range []struct{ raw, sold, net string }{
		{`{"sold_quantity":0,"net_proceeds":{"amount":1234567890123456.12345678,"currency_id":"USD","extra":"SECRET"}}`, "0", "1234567890123456.12345678"},
		{`{"sold_quantity":"3","net_proceeds":{"amount":"15","currency_id":"USD"}}`, "", ""},
		{`{"sold_quantity":-4,"net_proceeds":{"amount":15,"currency_id":"BRL"}}`, "", ""},
		{`{"sold_quantity":2147483648,"net_proceeds":["SECRET"]}`, "", ""},
	} {
		var d listingDetail
		if err := json.Unmarshal([]byte(tc.raw), &d); err != nil {
			t.Fatal(err)
		}
		if string(d.SoldQuantity) != tc.sold {
			t.Fatal(d.SoldQuantity)
		}
		if d.NetProceeds == nil || d.NetProceeds.Amount.String() != tc.net {
			// An empty json.Number reports "": its exact String is an alias.
			t.Fatalf("net: %+v expected %q", d.NetProceeds, tc.net)
		}
		b, err := json.Marshal(d)
		if err != nil || strings.Contains(string(b), "SECRET") {
			t.Fatalf("unsafe serialized cache: %s %v", b, err)
		}
	}
	for _, tc := range []struct {
		body   string
		status int
		want   bool
	}{
		{`{"status":"active","tags":["net_proceeds_prices"],"net_proceeds":{"amount":15,"currency_id":"USD"}}`, http.StatusOK, true},
		{`{"status":"active","tags":["net_proceeds_prices"],"net_proceeds":{"amount":15,"currency_id":"USD"}}`, http.StatusPartialContent, false},
		{`{"status":"active","net_proceeds":{"amount":15,"currency_id":"USD"}}`, http.StatusOK, false},
		{`{"status":"active","tags":["net_proceeds_prices",{}],"net_proceeds":{"amount":15,"currency_id":"USD"}}`, http.StatusOK, false},
		{`{"status":"active","tags":["net_proceeds_prices","dynamic_standard_price"],"net_proceeds":{"amount":15,"currency_id":"USD"}}`, http.StatusOK, false},
	} {
		var d listingDetail
		if err := json.Unmarshal([]byte(tc.body), &d); err != nil {
			t.Fatal(err)
		}
		if got := confirmedHistoryProceeds(d, tc.status) != nil; got != tc.want {
			t.Fatalf("same-response evidence: %s %d got %v", tc.body, tc.status, got)
		}
	}
	raw := []byte(`{"secure_thumbnail":"https://evil.example/private","picture":"https://http2.mlstatic.com/D_1.jpg","price":9999999999999999.12345678,"currency_id":"BRL","available_quantity":0,"sold_quantity":23,"status":"active","tags":["net_proceeds_prices"],"net_proceeds":{"amount":10.0001,"currency_id":"USD"},"last_updated":"2026-12-20T00:00:00Z"}`)
	got := historyItem("MLB1", "sku", raw)
	if !got.CacheConfirmed || got.Thumbnail != "https://http2.mlstatic.com/D_1.jpg" || got.Price != "9999999999999999.12345678" || got.Currency != "BRL" || got.Stock != "0" || got.Sold != "23" || got.NetUSD != "10.0001" || got.LastUpdated == "" {
		t.Fatalf("%+v", got)
	}
	for _, raw := range []string{
		`{"status":"active","tags":["net_proceeds_prices","dynamic_standard_price"],"net_proceeds":{"amount":10,"currency_id":"USD"}}`,
		`{"status":"active","tags":["net_proceeds_prices",{}],"net_proceeds":{"amount":10,"currency_id":"USD"}}`,
		`{"status":"active","tags":["net_proceeds_prices"],"net_proceeds":{"amount":10,"currency_id":"BRL"}}`,
		`{"status":"paused","tags":["net_proceeds_prices"],"net_proceeds":{"amount":10,"currency_id":"USD"}}`,
	} {
		if historyItem("MLB1", "sku", []byte(raw)).NetUSD != "" {
			t.Fatalf("unconfirmed net amount: %s", raw)
		}
	}
	got = historyItem("MLB1", "sku", []byte(`{"price":25,"currency_id":null,"sold_quantity":"0","available_quantity":-1,"last_updated":"wrong"}`))
	if got.Price != "" || got.Stock != "" || got.Sold != "" || got.LastUpdated != "" {
		t.Fatalf("invalid optional value: %+v", got)
	}
}

func TestPublicationHistoryMarketItemsPostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected request", 500)
	}))
	defer server.Close()
	s.apiURL = server.URL
	query := func(out *string, sql string, args ...any) {
		t.Helper()
		if err := db.QueryRow(ctx, sql, args...).Scan(out); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var parent, product, request string
	query(&parent, `SELECT seller_id FROM app.meli_store_connections WHERE id=$1`, store)
	query(&product, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title) VALUES($1,'mercadolibre','MLB','https://example.invalid/history','source','Private target') RETURNING id::text`, owner)
	t.Cleanup(func() {
		for _, sql := range []string{
			"DELETE FROM app.cbt_publication_identities WHERE request_id IN (SELECT request_id FROM app.cbt_publication_attempts WHERE own_product_id=$1)",
			"DELETE FROM app.cbt_publication_attempts WHERE own_product_id=$1", "DELETE FROM app.own_products WHERE id=$1",
		} {
			if _, e := db.Exec(context.Background(), sql, product); e != nil {
				t.Error(e)
			}
		}
	})
	query(&request, `INSERT INTO app.cbt_publication_attempts(owner_user_id,own_product_id,store_id,product_revision,site_id,logistic_type,parent_seller_id,site_seller_id,title_mode,site_family_name,payload,payload_sha256,state)
 VALUES($1,$2,$3,1,'MLB','remote',$4,'987654','platform_auto','family',decode('7b7d','hex'),decode(repeat('00',32),'hex'),'success') RETURNING request_id::text`, owner, product, store, parent)
	// Two durable variants; include sibling sites/logistics and misleading
	// owner-compatible lookalike caches to prove selection by exact ID.
	for _, v := range []struct{ key, sku, item, up string }{
		{strings.Repeat("1", 32), "SKU-red", "MLB9001", "MLBU9001"},
		{strings.Repeat("2", 32), "SKU-blue", "MLB9002", "MLBU9002"},
	} {
		exec(`INSERT INTO app.cbt_publication_identities(request_id,store_id,variant_key,seller_sku,verified_listing)
 VALUES($1,$2,$3,$4,jsonb_build_object('SKU',$4::text,'ItemID',$5::text,'SiteUPID',$6::text,
 'Scope',jsonb_build_object('ParentSellerID',$7::text,'SiteSellerID','987654','Site','MLB','Logistic','remote')))`, request, store, v.key, v.sku, v.item, v.up, parent)
	}
	const cached = `{"id":"MLB9001","site_id":"MLB","seller_id":987654,"user_product_id":"MLBU9001","partial":false,"secure_thumbnail":"https://http2.mlstatic.com/a.jpg","price":75.01234567,"currency_id":"BRL","available_quantity":0,"sold_quantity":23,"status":"active","tags":["net_proceeds_prices"],"net_proceeds":{"amount":15.001,"currency_id":"USD"},"last_updated":"2026-12-20T00:00:00Z"}`
	exec(`INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details) VALUES($1,'MLB','remote','MLB9001',$2::jsonb)`, store, cached)
	exec(`INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
 VALUES($1,'MLB','fulfillment','MLB9002',jsonb_set(jsonb_set($2::jsonb,'{id}','"MLB9002"'),'{user_product_id}','"MLBU9002"'))`, store, cached)
	read := func() PublicationHistoryRecord {
		t.Helper()
		got, e := s.PublicationHistoryWithItems(ctx, owner, "Private target", "success", 0)
		if e != nil || len(got) != 1 {
			t.Fatalf("history %v %+v", e, got)
		}
		return got[0]
	}
	first := read()
	if len(first.MarketItems) != 2 || !first.ScopeCurrent || first.MarketItems[0].Price != "75.01234567" || first.MarketItems[0].NetUSD != "15.001" ||
		first.MarketItems[0].Stock != "0" || first.MarketItems[0].Sold != "23" || first.MarketItems[1].CacheConfirmed || first.MarketItems[1].ListingID != "MLB9002" {
		t.Fatalf("%+v", first)
	}
	// A previously complete active item must not present its old market
	// fields when a valid newer same-scope notification reports pause/zero.
	exec(`UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour',operations_enabled=true WHERE id=$1`, store)
	var markets json.RawMessage
	if err := db.QueryRow(ctx, `SELECT marketplaces FROM app.meli_store_connections WHERE id=$1`, store).Scan(&markets); err != nil {
		t.Fatal(err)
	}
	mapping := listingNoticeMapping(markets)
	exec(`UPDATE app.meli_published_listings SET details=jsonb_set($2::jsonb,'{available_quantity}','8'::jsonb) WHERE store_id=$1 AND logistic_type='remote' AND listing_id='MLB9001'`, store, cached)
	notice := func(seller, logistic, marker, at string) {
		t.Helper()
		stamp, e := time.Parse(time.RFC3339, at)
		if e != nil {
			t.Fatal(e)
		}
		patch, e := json.Marshal(listingNoticePatch{Logistics: logistic, Mapping: marker, Fields: map[string]listingNoticeField{
			"status": {At: stamp, Value: json.RawMessage(`"paused"`)}, "available_quantity": {At: stamp, Value: json.RawMessage(`0`)},
		}})
		if e != nil {
			t.Fatal(e)
		}
		exec(`INSERT INTO app.meli_item_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,item_id,status,available_quantity,last_updated,checked_at,listing_patch)
 VALUES($1,$2,$3,$4,'MLB','MLB9001','paused',0,$5,now(),$6::jsonb)
 ON CONFLICT(store_id,site_id,seller_id,item_id) DO UPDATE SET last_updated=EXCLUDED.last_updated,checked_at=EXCLUDED.checked_at,listing_patch=EXCLUDED.listing_patch`,
			store, owner, parent, seller, stamp, string(patch))
	}
	known := func() {
		t.Helper()
		r := read()
		if len(r.MarketItems) != 2 || !r.MarketItems[0].CacheConfirmed || r.MarketItems[0].Stock != "8" || r.MarketItems[0].Price != "75.01234567" || r.MarketItems[0].NetUSD != "15.001" {
			t.Fatalf("valid full cache hidden: %+v", r)
		}
	}
	unknown := func() {
		t.Helper()
		r := read()
		if len(r.MarketItems) != 2 || !r.ScopeCurrent || r.MarketItems[0].ListingID != "MLB9001" || r.MarketItems[0].CacheConfirmed || r.MarketItems[0].Stock != "" || r.MarketItems[0].Price != "" || r.MarketItems[0].NetUSD != "" || r.MarketItems[0].Sold != "" {
			t.Fatalf("inconsistent market facts displayed: %+v", r)
		}
	}
	notice("987655", "remote", mapping, "2026-12-21T00:00:00Z")
	known()
	notice("987654", "fulfillment", mapping, "2026-12-21T00:00:00Z")
	known()
	notice("987654", "remote", strings.Repeat("a", 64), "2026-12-21T00:00:00Z")
	known()
	notice("987654", "remote", mapping, "2026-12-21T00:00:00Z")
	unknown()
	notice("987654", "remote", mapping, "2026-12-20T00:00:00Z")
	unknown()
	notice("987654", "remote", mapping, "2026-12-19T00:00:00Z")
	known()
	notice("987654", "remote", mapping, "2026-12-21T00:00:00Z")
	unknown()
	exec(`UPDATE app.meli_published_listings SET details=jsonb_set(details,'{last_updated}','"2026-12-22T00:00:00Z"') WHERE store_id=$1 AND logistic_type='remote'`, store)
	known()
	exec(`UPDATE app.meli_published_listings SET details=details-'last_updated' WHERE store_id=$1 AND logistic_type='remote'`, store)
	unknown()
	var retained string
	query(&retained, `SELECT details->>'status'||':'|| (details->>'available_quantity') FROM app.meli_published_listings WHERE store_id=$1 AND logistic_type='remote' AND listing_id='MLB9001'`, store)
	if retained != "active:8" {
		t.Fatalf("history mutated full cache: %s", retained)
	}
	exec(`DELETE FROM app.meli_item_notifications WHERE store_id=$1 AND item_id='MLB9001'`, store)
	exec(`UPDATE app.meli_published_listings SET details=$2::jsonb WHERE store_id=$1 AND logistic_type='remote'`, store, cached)
	if old, e := s.PublicationHistory(ctx, owner, "Private target", "success", 0); e != nil || len(old) != 1 || !reflect.DeepEqual(old[0], first.PublicationRecord) {
		t.Fatalf("historical record changed: %v %+v", e, old)
	}
	foreign, e := s.PublicationHistoryWithItems(ctx, store, "", "", 0)
	if e != nil || len(foreign) != 0 {
		t.Fatalf("cross owner: %v %+v", e, foreign)
	}
	for _, patch := range []struct{ path, value string }{
		{"seller_id", "987655"}, {"site_id", `"MLM"`}, {"id", `"MLB9999"`}, {"user_product_id", `"MLBU9999"`}, {"partial", "true"}, {"variations", "[{}]"},
	} {
		exec(`UPDATE app.meli_published_listings SET details=jsonb_set($2::jsonb,ARRAY[$3::text],$4::jsonb) WHERE store_id=$1 AND site_id='MLB' AND logistic_type='remote' AND listing_id='MLB9001'`, store, cached, patch.path, patch.value)
		if r := read(); len(r.MarketItems) != 2 || r.MarketItems[0].CacheConfirmed || r.MarketItems[0].Stock != "" {
			t.Fatalf("wrong cache %+v for %s", r, patch.path)
		}
	}
	exec(`UPDATE app.meli_published_listings SET details=$2::jsonb,detail_unavailable_at=now() WHERE store_id=$1 AND logistic_type='remote'`, store, cached)
	if r := read(); r.MarketItems[0].CacheConfirmed {
		t.Fatalf("unavailable cache %+v", r)
	}
	exec(`UPDATE app.meli_published_listings SET detail_unavailable_at=NULL WHERE store_id=$1 AND logistic_type='remote'`, store)
	exec(`UPDATE app.cbt_publication_identities SET verified_listing=jsonb_set(verified_listing,'{Scope,SiteSellerID}','"987655"') WHERE request_id=$1 AND variant_key=$2`, request, strings.Repeat("2", 32))
	if r := read(); len(r.MarketItems) != 0 {
		t.Fatalf("uncertain attempt %+v", r)
	}
	exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987655,"site_id":"MLB","logistic_type":"remote"}]' WHERE id=$1`, store)
	if r := read(); r.ScopeCurrent || len(r.MarketItems) != 0 {
		t.Fatalf("stale mapping %+v", r)
	}
	if requests.Load() != 0 {
		t.Fatal("unexpected platform dispatch")
	}
}
