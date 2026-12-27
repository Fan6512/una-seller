package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCatalogCachedEvidence(t *testing.T) {
	for _, c := range []struct {
		code                                        int
		site, logistic, actual, flag, product, want string
	}{
		{200, "MLB", "remote", "remote", "true", `"MLB123"`, "catalog"},
		{200, "MLB", "remote", "remote", "false", "null", "not_catalog"},
		{200, "MLB", "remote", "remote", "false", `"MLB123"`, "not_catalog"},
		{200, "MLB", "remote", "remote", "false", `{}`, "unknown"},
		{200, "MLB", "remote", "remote", "null", `"MLB123"`, "unknown"},
		{200, "MLB", "remote", "remote", `"true"`, `"MLB123"`, "unknown"},
		{200, "MLB", "remote", "remote", "true", `"MLM123"`, "unknown"},
		{200, "MLB", "remote", "remote", "true", "null", "unknown"},
		{206, "MLB", "remote", "remote", "false", "null", "unknown"},
		{200, "MLB", "remote", "", "true", `"MLB123"`, "unknown"},
		{200, "CBT", "", "", "true", `"CBT123"`, "unknown"},
	} {
		id := c.site + "123"
		raw := fmt.Sprintf(`{"id":%q,"site_id":%q,"seller_id":123,"user_logistic_type":%q,"catalog_listing":%s,"catalog_product_id":%s}`, id, c.site, c.actual, c.flag, c.product)
		if got := cachedCatalogEvidence(c.code, ListingScope{Site: c.site, Logistic: c.logistic}, id, "123", []byte(raw)); string(got) != c.want {
			t.Fatalf("%+v: %s", c, got)
		}
	}
	var item listingDetail
	if err := json.Unmarshal([]byte(`{"una_catalog_evidence":{"forged":true},"una_catalog_observed_at":"2026-12-26T00:00:00Z"}`), &item); err != nil || item.CatalogEvidence != "" || item.CatalogObservedAt != "" {
		t.Fatal("auxiliary input affected primary detail")
	}
	raw, e := mergePartialListing([]byte(`{"una_catalog_evidence":"catalog","una_catalog_observed_at":"2026-12-26T00:00:00Z"}`), []byte(`{"partial":true,"una_catalog_evidence":"unknown","una_catalog_observed_at":""}`))
	if e != nil || !strings.Contains(string(raw), `"una_catalog_evidence":"unknown"`) || !strings.Contains(string(raw), `"una_catalog_observed_at":""`) {
		t.Fatal("partial resurrected old evidence")
	}
}

func TestCatalogListingDetailRejectsAmbiguousEvidenceOnly(t *testing.T) {
	const identity = `"id":"MLB123","site_id":"MLB","seller_id":123,"user_logistic_type":"remote"`
	const positive = `"catalog_listing":true,"catalog_product_id":"MLB987"`
	for _, tc := range []struct {
		name, fields string
		want         catalogEvidence
	}{
		{"exact", identity + "," + positive, "catalog"},
		{"negative", identity + `,"catalog_listing":false,"catalog_product_id":null`, "not_catalog"},
		{"duplicate flag", identity + `,"catalog_listing":false,` + positive, "unknown"},
		{"duplicate same value", identity + `,"catalog_listing":true,` + positive, "unknown"},
		{"escaped duplicate", identity + `,"catalog\u005flisting":false,` + positive, "unknown"},
		{"alias flag", identity + `,"CATALOG_LISTING":true,"catalog_product_id":"MLB987"`, "unknown"},
		{"alias flag followed by canonical", identity + `,"CATALOG_LISTING":false,` + positive, "unknown"},
		{"canonical followed by alias", identity + "," + positive + `,"CATALOG_LISTING":true`, "unknown"},
		{"duplicate product", identity + "," + positive + `,"catalog_product_id":"MLB123"`, "unknown"},
		{"alias product", identity + "," + positive + `,"Catalog_Product_ID":"MLB123"`, "unknown"},
		{"flag missing", identity + `,"catalog_product_id":"MLB123"`, "unknown"},
		{"product missing", identity + `,"catalog_listing":true`, "unknown"},
		{"negative product missing", identity + `,"catalog_listing":false`, "unknown"},
		{"invalid flag type", identity + `,"catalog_listing":{"forged":true},"catalog_product_id":"MLB123"`, "unknown"},
		{"invalid product type", identity + `,"catalog_listing":false,"catalog_product_id":[]`, "unknown"},
		{"duplicate logistic", identity + "," + positive + `,"user_logistic_type":"remote"`, "unknown"},
		{"alias logistic", identity + "," + positive + `,"USER_LOGISTIC_TYPE":"remote"`, "unknown"},
		{"alias identity", identity + "," + positive + `,"SELLER_ID":123`, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, "{"+tc.fields+`,"title":"normal","una_catalog_evidence":"catalog","una_catalog_observed_at":"1900-01-01T00:00:00Z"}`)
			}))
			defer server.Close()
			s := Service{apiURL: server.URL, client: server.Client()}
			detail, _, err := s.fetchListingDetail(context.Background(), "fixture", "123", ListingScope{Site: "MLB", Logistic: "remote"}, "MLB123", &listingGETTiming{})
			if err != nil || detail.Title == nil || *detail.Title != "normal" || detail.CatalogEvidence != tc.want {
				t.Fatalf("err=%v evidence=%q", err, detail.CatalogEvidence)
			}
			data, err := json.Marshal(detail)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "unknown" {
				if detail.CatalogObservedAt != "" || !strings.Contains(string(data), `"una_catalog_observed_at":""`) {
					t.Fatal("unverified observation has timestamp")
				}
			} else {
				observed, e := time.Parse(time.RFC3339, string(detail.CatalogObservedAt))
				if e != nil || time.Since(observed) > 5*time.Second || observed.After(time.Now()) || !strings.Contains(string(data), `"una_catalog_observed_at":"`+string(detail.CatalogObservedAt)+`"`) {
					t.Fatal("missing server observation time")
				}
			}
		})
	}
}

func TestCatalogReadContract(t *testing.T) {
	s := catalogReadScope{expiresAt: time.Now().Add(30 * time.Second), owner: "o", store: "s", parentSeller: "123", childSeller: "234", authRevision: "r", site: "MLB", logistic: "remote", item: "MLB456", currency: "BRL", callerID: "123", clientID: "19876", verifiedCatalog: true, verifiedCBTCaller: true}
	const good = `{"item_id":"MLB456","currency_id":"BRL","status":"competing","current_price":140.50,"price_to_win":115.00,"net_proceeds":999,"winner":{"price":10}}`
	path := "/marketplace/items/MLB456/price_to_win?caller.id=123&client.id=19876"
	for _, c := range []struct {
		name                string
		scope               catalogReadScope
		code                int
		body                string
		afterChange, expect bool
		calls               int
	}{
		{"valid", s, 200, good, false, true, 1},
		{"listed", s, 200, strings.Replace(good, "competing", "listed", 1), false, true, 1},
		{"null suggestion", s, 200, strings.Replace(good, "115.00", "null", 1), false, true, 1},
		{"future", s, 200, strings.Replace(good, "competing", "some_new_state", 1), false, false, 1},
		{"another listing", s, 200, strings.Replace(good, "MLB456", "MLB457", 1), false, false, 1},
		{"other currency", s, 200, strings.Replace(good, "BRL", "USD", 1), false, false, 1},
		{"negative", s, 200, strings.Replace(good, "115.00", "-1", 1), false, false, 1},
		{"string amount", s, 200, strings.Replace(good, "115.00", `"115.00"`, 1), false, false, 1},
		{"ambiguous", s, 200, strings.Replace(good, `"item_id":`, `"item_id":"MLB457","item_id":`, 1), false, false, 1},
		{"trailing", s, 200, good + "{}", false, false, 1},
		{"oversize", s, 200, good + strings.Repeat(" ", maxCatalogResponse), false, false, 1},
		{"partial", s, 206, good, false, false, 1}, {"forbidden", s, 403, good, false, false, 1}, {"no record", s, 404, good, false, false, 1}, {"limited", s, 429, good, false, false, 1},
		{"scope changed", s, 200, good, true, false, 1},
		{"expired", func() catalogReadScope { r := s; r.expiresAt = time.Now().Add(-time.Minute); return r }(), 200, good, false, false, 0},
		{"unattested", func() catalogReadScope { r := s; r.verifiedCBTCaller = false; return r }(), 200, good, false, false, 0},
		{"ineligible", func() catalogReadScope { r := s; r.verifiedCatalog = false; return r }(), 200, good, false, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			sends := 0
			out, err := observeCatalog(context.Background(), c.scope, func(context.Context) (catalogReadScope, error) {
				r := c.scope
				if c.afterChange && sends > 0 {
					r.authRevision = "new"
				}
				return r, nil
			}, func(ctx context.Context, p string) (int, io.ReadCloser, error) {
				sends++
				if p != path {
					t.Fatalf("path %q", p)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("missing deadline")
				}
				return c.code, io.NopCloser(strings.NewReader(c.body)), nil
			})
			if sends != c.calls || (err == nil) != c.expect {
				t.Fatalf("sends=%d err=%v", sends, err)
			}
			if !c.expect {
				if out != (catalogObservation{}) || !errors.Is(err, errCatalogUnknown) {
					t.Fatal("non-empty failure")
				}
				return
			}
			if out.currentBuyerPrice != "140.50" || out.currency != "BRL" {
				t.Fatal(out)
			}
			want := "115.00"
			if c.name != "valid" {
				want = ""
			}
			if out.suggestedBuyerPrice != want {
				t.Fatal(out)
			}
		})
	}
	for _, v := range []string{"winning", "sharing_first_place"} {
		if got, e := projectCatalog(s, []byte(strings.Replace(good, "competing", v, 1))); e != nil || got.status != v {
			t.Fatal(v, got, e)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, check := range []func(context.Context) (catalogReadScope, error){
		func(context.Context) (catalogReadScope, error) { return s, nil }, func(context.Context) (catalogReadScope, error) { return catalogReadScope{}, errors.New("gone") },
	} {
		_, e := observeCatalog(ctx, s, check, func(context.Context, string) (int, io.ReadCloser, error) {
			t.Fatal("unauthorized send")
			return http.StatusOK, nil, nil
		})
		if !errors.Is(e, errCatalogUnknown) {
			t.Fatal(e)
		}
	}
}

func TestCatalogListingDetailUsesOnlyExistingGET(t *testing.T) {
	for _, tc := range []struct {
		code     int
		seller   string
		flag     string
		want     catalogEvidence
		rejected bool
	}{
		{200, "123", "true", "catalog", false}, {206, "123", "true", "unknown", false}, {200, "999", "true", "", true}, {200, "123", `{"unexpected":1}`, "unknown", false},
	} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Method != "GET" || r.URL.RequestURI() != "/marketplace/items/MLB123?include_attributes=all" {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			}
			w.WriteHeader(tc.code)
			io.WriteString(w, `{"id":"MLB123","site_id":"MLB","seller_id":`+tc.seller+`,"user_logistic_type":"remote","catalog_listing":`+tc.flag+`,"catalog_product_id":"MLB789","una_catalog_evidence":"catalog"}`)
		}))
		s := Service{apiURL: server.URL, client: server.Client()}
		detail, _, e := s.fetchListingDetail(context.Background(), "fixture", "123", ListingScope{Site: "MLB", Logistic: "remote"}, "MLB123", &listingGETTiming{})
		server.Close()
		if (e != nil) != tc.rejected || calls != 1 || detail.CatalogEvidence != tc.want {
			t.Fatalf("%+v got=%q calls=%d e=%v", tc, detail.CatalogEvidence, calls, e)
		}
	}
}
