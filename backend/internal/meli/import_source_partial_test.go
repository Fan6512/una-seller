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
)

const partialRoot = "/marketplace/items/CBT1?include_attributes=all"
const partialFacts = `"title":"Shoe","category_id":"CBT123","pictures":[{"id":"p"}],"attributes":[{"id":"BRAND","value_name":"Test"}],"variations":[]`
const partialParent = `{"id":"CBT1","site_id":"CBT","seller_id":100,` + partialFacts + `}`

func TestImportSourcePartialBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, path, body string
		code             int
		ok               bool
	}{
		{"ordinary", partialRoot, `{"id":"CBT1"}`, 200, true},
		{"no grid", partialRoot, partialParent, 206, true},
		{"child", "/marketplace/items/MLM1?include_attributes=all", `{"id":"MLM1","site_id":"MLM","seller_id":201,"user_logistic_type":"remote","cbt_item_id":"CBT1",` + strings.Replace(partialFacts, "CBT123", "MLM123", 1) + `}`, 206, true},
		{"range", partialRoot, partialParent, 206, false},
		{"non item", "/items/CBT1/marketplace_items", partialParent, 206, false},
		{"description", "/marketplace/items/CBT1/description", partialParent, 206, false},
		{"missing parent", "/marketplace/items/MLM1?include_attributes=all", `{"id":"MLM1","site_id":"MLM","seller_id":201,"user_logistic_type":"remote",` + strings.Replace(partialFacts, "CBT123", "MLM123", 1) + `}`, 206, false},
		{"seller", partialRoot, strings.Replace(partialParent, `"seller_id":100,`, "", 1), 206, false},
		{"id", partialRoot, strings.Replace(partialParent, "CBT1", "CBT9", 1), 206, false},
		{"site", partialRoot, strings.Replace(partialParent, `"CBT"`, `"MLB"`, 1), 206, false},
		{"parent", partialRoot, strings.Replace(partialParent, `"id"`, `"cbt_item_id":"CBT2","id"`, 1), 206, false},
		{"title", partialRoot, strings.Replace(partialParent, "Shoe", " ", 1), 206, false},
		{"category", partialRoot, strings.Replace(partialParent, "CBT123", "MLM123", 1), 206, false},
		{"pictures", partialRoot, strings.Replace(partialParent, `{"id":"p"}`, "", 1), 206, false},
		{"attributes", partialRoot, strings.Replace(partialParent, `"attributes"`, `"missing"`, 1), 206, false},
		{"variations", partialRoot, strings.Replace(partialParent, "[]", "null", 1), 206, false},
		{"error", partialRoot, strings.Replace(partialParent, `"id"`, `"error":"failed","id"`, 1), 206, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.name == "range" {
					w.Header().Set("Content-Range", "bytes 0-9/20")
				}
				w.WriteHeader(tc.code)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			s := Service{apiURL: srv.URL, client: srv.Client()}
			var raw json.RawMessage
			err := s.importSourceGetter(context.Background(), "fixture")(tc.path, &raw)
			if (err == nil) != tc.ok || (!tc.ok && raw != nil) {
				t.Fatalf("err=%v, raw=%s", err, raw)
			}
		})
	}
}

func TestImportSourcePartialLegacyPG(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := context.Background()
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	const attrs = `[{"id":"SIZE_GRID_ID","value_id":"123","value_name":"123"}]`
	const rows = `[{"id":10,"attribute_combinations":[{"id":"SIZE","value_name":"S"}],"attributes":[{"id":"SIZE_GRID_ROW_ID","value_name":"123:1"}]}]`
	parent := fmt.Sprintf(`{"id":"CBT1","site_id":"CBT","seller_id":%s,"title":"Shoe","category_id":"CBT123","pictures":[{"id":"p"}],"attributes":%s,"variations":%s}`, merchant, attrs, rows)
	for _, tc := range []struct {
		name, body  string
		failMapping bool
	}{
		{"success", parent, false}, {"wrong merchant", strings.Replace(parent, merchant, "999", 1), false},
		{"missing mapping", parent, true}, {"nested UP", strings.Replace(parent, `"site_id"`, `"user_product_id":"CBTU1","site_id"`, 1), false},
		{"empty grid", strings.Replace(parent, `"value_name":"123"`, `"value_name":""`, 1), false},
		{"grid conflict", strings.Replace(parent, "123:1", "456:1", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected write")
				}
				switch r.URL.Path {
				case "/marketplace/items/MLB1":
					fmt.Fprint(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT1","title":"Shoe","permalink":"https://produto.mercadolivre.com.br/MLB1"}`)
				case "/marketplace/items/CBT1":
					w.WriteHeader(206)
					fmt.Fprint(w, tc.body)
				case "/marketplace/items/CBT1/migration_live_listing":
					fmt.Fprint(w, `{"item_id":"CBT1","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`)
				case "/items/CBT1/marketplace_items":
					if tc.failMapping {
						w.WriteHeader(404)
						return
					}
					fmt.Fprint(w, `{"item_id":"CBT1","marketplace_items":[{"item_id":"MLB1","site_id":"MLB","user_id":987654,"logistic_type":"remote"}]}`)
				case "/marketplace/items/CBT1/description":
					fmt.Fprint(w, `{"plain_text":"Shoe"}`)
				default:
					t.Error(r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			s.apiURL = srv.URL
			s.client = srv.Client()
			scope := ListingScope{"MLB", "remote"}
			if _, err := s.ReadImportSource(ctx, "00000000-0000-4000-8000-000000000001", store, scope, "MLB1"); !errors.Is(err, ErrStoreNotFound) {
				t.Fatalf("owner: %v", err)
			}
			src, err := s.ReadImportSource(ctx, owner, store, scope, "MLB1")
			if tc.name != "success" {
				if err == nil || src.Legacy != nil || src.Key.ID != "" {
					t.Fatalf("returned source: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			c, err := projectImportProduct(src)
			if err != nil {
				t.Fatal(err)
			}
			f := c.Product.ListingFields
			if string(c.Source.Legacy.Attributes) != attrs || string(c.Source.Legacy.Variations) != rows || (*f.CategoryAttributes)[0].ValueID != "123" || (*f.Variants)[0].Attributes["SIZE_GRID_ROW_ID"] != "123:1" {
				t.Fatal("size grid lost")
			}
		})
	}
}

func TestWB06D35CPartialFamilyProof(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	const link = `{"item_id":"MLM11","site_id":"MLM","logistic_type":"remote","user_id":201,"parent_id":"CBT1","parent_user_id":100,"user_product_id":"MLMU11","siteless_user_product_id":"U1"}`
	const second = `[{"item_id":"CBT2","owner_id":100,"site_id":"CBT","siteless_user_product_id":"U2","site_items":[{"item_id":"MLM21","site_id":"MLM","logistic_type":"remote","user_id":201,"parent_id":"CBT2","parent_user_id":100,"user_product_id":"MLMU21","siteless_user_product_id":"U2"}]}]`
	for _, tc := range []struct{ name, body string }{
		{"complete", second},
		{"sibling seller", second},
		{"sibling without parent links", second},
		{"hidden nested UP", second},
		{"sibling UP", second},
		{"absent", "[]"},
		{"foreign", strings.Replace(second, "100", "999", 1)}, {"duplicate root", strings.ReplaceAll(second, "CBT2", "CBT1")}, {"member conflict", strings.ReplaceAll(second, "U2\"", "U3\"")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtures := map[string]string{
				"/marketplace/items/MLM11?include_attributes=all": `{"id":"MLM11","site_id":"MLM","seller_id":201,"user_logistic_type":"remote","cbt_item_id":"CBT1","user_product_id":"MLMU11"}`,
				partialRoot:                             strings.TrimSuffix(partialParent, "}") + `,"user_product_id":"CBTU1","marketplace_items":[` + link + `]}`,
				"/user-products/U1":                     `{"id":"U1","user_id":100,"family_id":500}`,
				"/sites/CBT/user-products-families/500": `{"family_id":500,"user_id":100,"user_products_ids":["U1","U2"]}`,
				"/marketplace/user-products/U1/mapping": `[{"item_id":"CBT1","owner_id":100,"site_id":"CBT","siteless_user_product_id":"U1","site_items":[` + link + `]}]`,
				"/user-products/MLMU11":                 `{"id":"MLMU11","user_id":201,"family_id":601}`,
				"/marketplace/user-products/U2/mapping": tc.body,
			}
			const selected = "/marketplace/items/MLM11?include_attributes=all"
			if tc.name == "hidden nested UP" || tc.name == "sibling without parent links" {
				fixtures[selected] = strings.Replace(fixtures[selected], `"user_product_id"`, `"siteless_user_product_id":"U1","user_product_id"`, 1)
				fixtures[partialRoot] = partialParent
				if tc.name == "hidden nested UP" {
					fixtures[partialRoot] = strings.Replace(partialParent, "[]", `[{"id":10,"attributes":[{"id":"SIZE","value_name":"M"}]}]`, 1)
				}
			}
			if strings.HasPrefix(tc.name, "sibling") {
				const br = `{"item_id":"MLB12","site_id":"MLB","logistic_type":"remote","user_id":202,"parent_id":"CBT1","parent_user_id":100,"user_product_id":"MLBU12","siteless_user_product_id":"U1"}`
				sibling := strings.Replace(br, "202", "999", 1)
				if tc.name == "sibling UP" {
					sibling = strings.Replace(br, `"U1"`, `"U2"`, 1)
				}
				fixtures[partialRoot] = strings.Replace(fixtures[partialRoot], link, link+","+sibling, 1)
				const mapping = "/marketplace/user-products/U1/mapping"
				fixtures[mapping] = strings.Replace(fixtures[mapping], link, link+","+br, 1)
				if tc.name == "sibling without parent links" {
					fixtures[mapping] = strings.Replace(fixtures[mapping], br, sibling, 1)
				}
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.RequestURI()
				if path == partialRoot {
					w.WriteHeader(206)
				}
				if fixtures[path] == "" {
					t.Error(path)
				}
				fmt.Fprint(w, fixtures[path])
			}))
			defer srv.Close()
			s := Service{apiURL: srv.URL, client: srv.Client()}
			got, err := readImportIdentityCandidateWithFamilyProof(owner, "100", importTestMarkets(), ListingScope{"MLM", "remote"}, "201", "MLM11", s.importSourceGetter(context.Background(), "fixture"), &copyBatchFamilyProgress{})
			if tc.name == "complete" {
				if err != nil || got.FamilyProof == nil || len(got.FamilyProof.MemberIDs) != 2 {
					t.Fatalf("proof: %v", err)
				}
			} else if err == nil || got.FamilyProof != nil || got.Key.ID != "" {
				t.Fatalf("incomplete proof: %v", err)
			}
		})
	}
}

func TestImportSourcePartialUPGridRowStaysOnVariant(t *testing.T) {
	src := wb06CopyUPFixture("11111111-1111-4111-8111-111111111111", "100", "500")
	src.Variants = src.Variants[:1]
	v := &src.Variants[0]
	v.Aliases[0].Item.Title = "Shoe"
	v.Aliases[0].Item.Permalink = "https://articulo.mercadolibre.com.mx/MLM11"
	v.Aliases[0].Description = "Source description"
	const facts = `[{"id":"SIZE_GRID_ID","value_name":"123"},{"id":"SIZE_GRID_ROW_ID","value_name":"123:1"}]`
	raw := strings.Replace(partialParent, `[{"id":"BRAND","value_name":"Test"}]`, facts, 1)
	raw = strings.Replace(raw, `"site_id"`, `"user_product_id":"CBTU1","site_id"`, 1)
	if err := validatePartialImportItem(partialRoot, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(raw), &v.Parents[0]); err != nil {
		t.Fatal(err)
	}
	c, err := projectImportProduct(src)
	if err != nil {
		t.Fatal(err)
	}
	f := c.Product.ListingFields
	if len(*f.CategoryAttributes) != 1 || (*f.CategoryAttributes)[0].ID != "SIZE_GRID_ID" || (*f.Variants)[0].Attributes["SIZE_GRID_ROW_ID"] != "123:1" || string(c.Source.Variants[0].Parents[0].Attributes) != facts {
		t.Fatal("UP grid row detached")
	}
}

// A26-shaped inactive child: a missing parent is never filled from a local
// snapshot. Only a complete fresh response for the same identity can recover.
func TestWB06D35CPartialItemBoundedRecovery(t *testing.T) {
	const path = "/marketplace/items/MLM1?include_attributes=all"
	const missing = `{"id":"MLM1","site_id":"MLM","seller_id":201,"user_logistic_type":"remote","status":"inactive",` + partialFacts + `}`
	first := strings.Replace(missing, "CBT123", "MLM123", 1)
	complete := strings.Replace(first, `"status"`, `"cbt_item_id":"CBT1","status"`, 1)
	grid := strings.Replace(complete, `{"id":"BRAND","value_name":"Test"}`, `{"id":"SIZE_GRID_ID","value_name":"123"}`, 1)
	grid = strings.Replace(grid, `"variations":[]`, `"variations":[{"id":10,"attribute_combinations":[{"id":"SIZE","value_name":"S"}],"attributes":[{"id":"SIZE_GRID_ROW_ID","value_name":"123:1"}]}]`, 1)
	partialGrid := strings.Replace(grid, `"cbt_item_id":"CBT1",`, "", 1)
	for _, tc := range []struct {
		name, initial, next string
		status, calls       int
		ok                  bool
	}{
		{"recover 200", first, complete, 200, 2, true},
		{"recover 206", first, complete, 206, 2, true},
		{"recover with grid and variant", partialGrid, grid, 200, 2, true},
		{"lost grid and variant", partialGrid, complete, 200, 2, false},
		{"variant identity drift", partialGrid, strings.Replace(grid, `"id":10`, `"id":20`, 1), 200, 2, false},
		{"grid row drift", partialGrid, strings.Replace(grid, "123:1", "123:2", 1), 206, 2, false},
		{"variant option drift", partialGrid, strings.Replace(grid, `"value_name":"S"`, `"value_name":"M"`, 1), 200, 2, false},
		{"still missing", first, first, 206, 2, false},
		{"incomplete 200", first, `{"id":"MLM1"}`, 200, 2, false},
		{"foreign seller", first, strings.Replace(complete, "201", "999", 1), 200, 2, false},
		{"status drift", first, strings.Replace(complete, "inactive", "active", 1), 200, 2, false},
		{"conflicting parents", strings.Replace(complete, `"status"`, `"parent_item_id":"CBT2","status"`, 1), complete, 200, 1, false},
		{"missing title", strings.Replace(complete, `"title":"Shoe",`, "", 1), complete, 200, 2, true},
		{"malformed variants", strings.Replace(complete, `"variations":[]`, `"variations":{}`, 1), complete, 200, 1, false},
		{"429", first, "", 429, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			get := retryIncompleteImportItem(func(p string, dst any) error {
				calls++
				if p != path || calls > 2 {
					t.Fatalf("unexpected recovery GET %s (%d)", p, calls)
				}
				body, status := tc.initial, http.StatusPartialContent
				if calls == 2 {
					body, status = tc.next, tc.status
				}
				if status == http.StatusTooManyRequests {
					return ListingPlatformError(status)
				}
				if status == http.StatusPartialContent {
					if err := validatePartialImportItem(p, []byte(body)); err != nil {
						return err
					}
				}
				return json.Unmarshal([]byte(body), dst)
			})
			var raw json.RawMessage
			err := get(path, &raw)
			if calls != tc.calls || (err == nil) != tc.ok || (!tc.ok && raw != nil) {
				t.Fatalf("calls=%d err=%v returned=%v", calls, err, raw != nil)
			}
			if tc.ok && string(raw) != tc.next {
				t.Fatal("recovery did not return the complete fresh body")
			}
		})
	}
}
