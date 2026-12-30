package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestListingActionScope(t *testing.T) {
	paused := "paused"
	family := json.Number("123")
	d := listingDetail{ID: "MLB1", Status: &paused, Family: &family, Pictures: json.RawMessage(`[{"id":"one"}]`), NetProceeds: &publicationHistoryProceeds{Currency: "USD", Amount: "5"}}
	for _, tc := range []struct {
		a    ListingAction
		want string
	}{
		{ListingAction{Kind: "resume", Confirm: "item"}, `{"listing_sites":[{"listing_id":"MLB1","status":"active"}]}`},
		{ListingAction{Kind: "delete", Confirm: "delete"}, `{"listing_sites":[{"deleted":true,"listing_id":"MLB1"}]}`},
		{ListingAction{Kind: "net", Confirm: "item", Value: "51.99"}, `{"listing_sites":[{"listing_id":"MLB1","net_proceeds":51.99}]}`},
		{ListingAction{Kind: "stock", Confirm: "shared", Value: "0", Logistic: "cross_docking"}, `{"available_quantity":0}`},
		{ListingAction{Kind: "stock", Confirm: "shared", Value: "8", Logistic: "remote", Warehouse: "W1", Node: "N1"}, `{"locations":[{"network_node_id":"N1","quantity":8,"store_id":"W1"}]}`},
		{ListingAction{Kind: "pictures", Confirm: "shared", Original: []string{"one"}, Pictures: []string{"two", "one"}}, `{"pictures":[{"id":"two"},{"id":"one"}]}`},
		{ListingAction{Kind: "title", Confirm: "family:123", Value: "Dress"}, `{"listing_sites":[{"family_name":"Dress","listing_id":"MLB1"}]}`},
		{ListingAction{Kind: "description", Confirm: "item", Value: "Cotton"}, `{"listing_sites":[{"description":{"plain_text":"Cotton"},"listing_id":"MLB1"}]}`},
	} {
		b, e := tc.a.payload(d)
		raw, _ := json.Marshal(b)
		if e != nil || string(raw) != tc.want {
			t.Fatalf("%s %s %v", tc.a.Kind, raw, e)
		}
		tc.a.Confirm = ""
		if _, e := tc.a.payload(d); e == nil {
			t.Fatal("missing confirmation", tc.a.Kind)
		}
	}
	paused = "active"
	for _, a := range []ListingAction{
		{Kind: "delete", Confirm: "delete"}, {Kind: "title", Confirm: "family:444", Value: "Wrong"},
		{Kind: "stock", Logistic: "remote", Confirm: "shared", Value: "1"},
		{Kind: "pictures", Confirm: "shared", Pictures: []string{"three"}},
		{Kind: "package", Confirm: "shared", Package: map[string]string{"sku": "1"}},
	} {
		if _, e := a.payload(d); e == nil {
			t.Fatal("accepted invalid", a.Kind)
		}
	}
}

func TestListingActionPostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := t.Context()
	s.cfg.ListingActionsEnabled = true
	var parent string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET read_only_protection=true,publication_enabled=true,access_token_expires_at=now()+interval '1 hour' WHERE id=$1 RETURNING seller_id`, store).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string) {
		if _, e := db.Exec(ctx, sql, store); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
 VALUES($1,'MLB','remote','MLB1','{"id":"MLB1","site_id":"MLB","seller_id":987654,"status":"active","user_product_id":"MLBU1","siteless_user_product_id":"U1"}')`)
	exec(`UPDATE app.meli_store_connections
  SET marketplaces=marketplaces||'[{"user_id":987655,"site_id":"MLM","logistic_type":"remote"}]'::jsonb WHERE id=$1`)
	exec(`INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
 VALUES($1,'MLM','remote','MLM2','{"id":"MLM2","site_id":"MLM","seller_id":987655,"user_product_id":"MLMU2","siteless_user_product_id":"U1","family_id":1}'),
       ($1,'MLM','remote','MLM3','{"id":"MLM3","site_id":"MLM","seller_id":987655,"user_product_id":"MLMU3","siteless_user_product_id":"U2","family_id":1}')`)
	defer db.Exec(context.Background(), "DELETE FROM app.meli_order_listing_backfills WHERE store_id=$1", store)
	defer db.Exec(context.Background(), "DELETE FROM app.meli_listing_actions WHERE store_id=$1", store)
	var puts, uploads atomic.Int32
	var applied, finished, wrongStockIdentity, picturesApplied atomic.Bool
	var taskOutcome atomic.Int32
	var quantity atomic.Int32
	quantity.Store(3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pictures/items/upload":
			uploads.Add(1)
			f, _, e := r.FormFile("file")
			if r.Method != "POST" || e != nil {
				t.Error("bad upload")
				return
			}
			defer f.Close()
			if _, e := png.Decode(f); e != nil {
				t.Error(e)
			}
			if uploads.Load() == 2 {
				w.WriteHeader(504)
				return
			}
			fmt.Fprint(w, `{"id":"CBT-picture"}`)
		case "/user-products/MLBU1/stock":
			stockUP := "MLBU1"
			if wrongStockIdentity.Load() {
				stockUP = "MLMU9"
			}
			fmt.Fprintf(w, `{"id":%q,"user_id":987654,"locations":[
    {"type":"seller_warehouse","store_id":"W1","network_node_id":"N1","quantity":%d},
    {"type":"seller_warehouse","store_id":"W2","network_node_id":"N2","quantity":14},
    {"type":"meli_facility","store_id":"W3","network_node_id":"N3","quantity":50}
   ]}`, stockUP, quantity.Load())
		case "/marketplace/items/MLB1":
			status := "active"
			if applied.Load() {
				status = "paused"
			}
			pictures := `[{"id":"one"},{"id":"two"}]`
			if picturesApplied.Load() {
				pictures = `[{"id":"two"},{"id":"one"}]`
			}
			fmt.Fprintf(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"user_product_id":"MLBU1","siteless_user_product_id":"U1","user_logistic_type":"remote","status":%q,"available_quantity":8,"pictures":%s,"tags":["net_proceeds_prices"],"net_proceeds":{"amount":12,"currency_id":"USD"}}`, status, pictures)
		case "/marketplace/items/MLM2":
			fmt.Fprint(w, `{"id":"MLM2","site_id":"MLM","seller_id":987655,"user_product_id":"MLMU2","siteless_user_product_id":"U1","user_logistic_type":"remote","status":"active","pictures":[{"id":"one"},{"id":"two"}]}`)
		case "/marketplace/user-products/U1/mapping":
			fmt.Fprintf(w, `[{"owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U1","site_items":[{"item_id":"MLB1","site_id":"MLB","logistic_type":"remote"},{"item_id":"MLM2","site_id":"MLM","logistic_type":"remote"}]}]`, parent)
		case "/marketplace/items/MLB1/prices/automate":
			fmt.Fprint(w, `{"item_id":"MLB1","status":"ACTIVE","item_rule":{"rule_id":"INT_EXT"}}`)
		case "/user-products-families/tasks/task1":
			switch taskOutcome.Load() {
			case 1:
				fmt.Fprint(w, `{"task_id":"task1","status":"finished","user_products":[{"id":"MLBU1","status":"succeeded"},{"id":"MLBU1","status":"failed"}]}`)
				return
			case 2:
				fmt.Fprint(w, `{"task_id":"task1","status":"finished","user_products":[{"id":"MLBU1","status":"succeeded"},{"id":"U1","status":"failed"}]}`)
				return
			}
			product := "MLBU9"
			if finished.Load() {
				product = "MLBU1"
			}
			fmt.Fprintf(w, `{"task_id":"task1","status":"finished","user_products":[{"id":%q,"status":"succeeded"}]}`, product)
		case "/global/user-products/U1":
			if r.Method != "PUT" {
				t.Error("wrong method")
			}
			switch puts.Add(1) {
			case 1:
				w.WriteHeader(206)
				fmt.Fprint(w, `{"id":"U1","success":true,"listing_sites":[{"id":"MLB1","success":false,"errors":[{"code":5014}]}]}`)
			case 2:
				// Accepted, but exact field read-back has not caught up yet.
				fmt.Fprint(w, `{"id":"U1","success":true}`)
			case 3:
				w.WriteHeader(206)
				fmt.Fprint(w, `{"id":"U1","success":true,"listing_sites":[{"listing_id":"MLB1","success":false,"errors":{"cause":[{"cause_id":5120}]}}]}`)
			case 4:
				fmt.Fprint(w, `{"id":"U1","success":true,"listing_sites":[{"id":"MLB1","task_id":"task1"}]}`)
			case 5:
				var payload json.RawMessage
				if json.NewDecoder(r.Body).Decode(&payload) != nil || string(payload) != `{"locations":[{"network_node_id":"N1","quantity":8,"store_id":"W1"}]}` {
					t.Errorf("unexpected stock write: %s", payload)
				}
				// The success receipt alone and the item total of 8 do not prove node N1 changed.
				fmt.Fprint(w, `{"id":"U1","success":true,"locations":[{"store_id":"W1","network_node_id":"N1","success":true}]}`)
			case 6, 7:
				var payload json.RawMessage
				if json.NewDecoder(r.Body).Decode(&payload) != nil || string(payload) != `{"pictures":[{"id":"two"},{"id":"one"}]}` {
					t.Errorf("unexpected picture write: %s", payload)
				}
				if puts.Load() == 6 {
					w.WriteHeader(400)
				} else {
					// Terminal receipt is present; exact gallery read-back is delayed.
					fmt.Fprint(w, `{"id":"U1","success":true}`)
				}
			default:
				t.Error("unexpected replay")
			}
		default:
			t.Error("unexpected path", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	run := func(n int, kind, expected string) {
		a := ListingAction{Request: fmt.Sprintf("12345678-1234-4000-8000-%012d", n), Kind: kind, Site: "MLB", Logistic: "remote", Confirm: "item", Value: "13.50"}
		r := s.ApplyListingAction(ctx, owner, store, "MLB1", a)
		if r.State != expected {
			t.Fatalf("%s expected %s got %+v", kind, expected, r)
		}
	}
	run(1, "pause", "failed")
	exec("UPDATE app.meli_store_connections SET read_only_protection=false WHERE id=$1")
	run(2, "net", "failed")
	if puts.Load() != 0 {
		t.Fatal("read-only or price automation bypass")
	}
	pic := ListingAction{Request: "12345678-1234-4000-8000-000000000099", Site: "MLB", Logistic: "remote", Kind: "upload", Confirm: "upload", Image: []byte("invalid")}
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", pic); r.State != "failed" {
		t.Fatal(r)
	}
	var buf bytes.Buffer
	if e := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); e != nil {
		t.Fatal(e)
	}
	pic.Image = buf.Bytes()
	for _, request := range []string{pic.Request, pic.Request, "12345678-1234-4000-8000-000000000100"} {
		pic.Request = request
		if r := s.ApplyListingAction(ctx, owner, store, "MLB1", pic); r.State != "verified" || r.Message != "CBT-picture" {
			t.Fatal(r)
		}
	}
	crossSiteUpload := pic
	crossSiteUpload.Request, crossSiteUpload.Site = "12345678-1234-4000-8000-000000000103", "MLM"
	if r := s.ApplyListingAction(ctx, owner, store, "MLM2", crossSiteUpload); r.State != "verified" || r.Message != "CBT-picture" {
		t.Fatal(r)
	}
	if uploads.Load() != 1 {
		t.Fatal("upload replay")
	}
	buf.Reset()
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 5, 5))); err != nil {
		t.Fatal(err)
	}
	pic.Image = buf.Bytes()
	for _, request := range []string{"12345678-1234-4000-8000-000000000101", "12345678-1234-4000-8000-000000000102"} {
		pic.Request = request
		if result := s.ApplyListingAction(ctx, owner, store, "MLB1", pic); result.State != "pending" {
			t.Fatal(result)
		}
	}
	if uploads.Load() != 2 {
		t.Fatal("ambiguous upload replayed")
	}
	run(3, "pause", "rejected")
	run(4, "pause", "pending")
	run(5, "pause", "pending")
	applied.Store(true)
	run(6, "verify", "verified")
	run(4, "pause", "verified")
	var status string
	if err := db.QueryRow(ctx, "SELECT details->>'status' FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB1'", store).Scan(&status); err != nil || status != "paused" || puts.Load() != 2 {
		t.Fatal(status, err, puts.Load())
	}
	run(4, "resume", "failed")
	run(7, "resume", "rejected")
	applied.Store(false)
	run(8, "resume", "pending")
	finished.Store(true)
	taskOutcome.Store(1)
	run(9, "verify", "pending")
	taskOutcome.Store(2)
	run(9, "verify", "pending")
	if puts.Load() != 4 {
		t.Fatal("ambiguous task released a permit or repeated the write")
	}
	taskOutcome.Store(0)
	exec(`UPDATE app.meli_published_listings SET details=details||'{"last_updated":"2030-01-01T00:00:00Z"}'::jsonb WHERE store_id=$1`)
	run(9, "verify", "pending")
	exec(`UPDATE app.meli_published_listings SET details=details-'last_updated' WHERE store_id=$1`)
	run(9, "verify", "verified")
	lookup := ListingAction{Request: "12345678-1234-4000-8000-000000000012", Site: "MLB", Logistic: "remote", Kind: "stock_nodes"}
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", lookup); r.State != "verified" || len(r.Locations) != 2 || *r.Locations[0].Quantity != 3 {
		t.Fatal(r)
	}
	wrongStockIdentity.Store(true)
	run(12, "stock_nodes", "failed")
	wrongStockIdentity.Store(false)
	stock := ListingAction{Request: "12345678-1234-4000-8000-000000000010", Site: "MLB", Logistic: "remote", Kind: "stock", Confirm: "shared", Value: "8", Warehouse: "W3", Node: "N3"}
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", stock); r.State != "rejected" || puts.Load() != 4 {
		t.Fatal(r, puts.Load())
	}
	stock.Request, stock.Warehouse, stock.Node = "12345678-1234-4000-8000-000000000011", "W1", "N1"
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", stock); r.State != "pending" {
		t.Fatal(r)
	}
	run(13, "verify", "pending")
	quantity.Store(8)
	wrongStockIdentity.Store(true)
	run(13, "verify", "pending")
	wrongStockIdentity.Store(false)
	run(13, "verify", "verified")
	stock.Request = "12345678-1234-4000-8000-000000000014"
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", stock); r.State != "verified" || puts.Load() != 5 {
		t.Fatal(r, puts.Load())
	}
	pictures := ListingAction{Request: "12345678-1234-4000-8000-000000000015", Site: "MLB", Logistic: "remote", Kind: "pictures", Confirm: "shared", Original: []string{"one", "two"}, Pictures: []string{"two", "one"}}
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", pictures); r.State != "rejected" {
		t.Fatal(r)
	}
	pictures.Request = "12345678-1234-4000-8000-000000000016"
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", pictures); r.State != "pending" {
		t.Fatal(r)
	}
	pictures.Request = "12345678-1234-4000-8000-000000000017"
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", pictures); r.State != "pending" || puts.Load() != 7 {
		t.Fatal(r, puts.Load())
	}
	crossSitePictures := pictures
	crossSitePictures.Request, crossSitePictures.Site = "12345678-1234-4000-8000-000000000019", "MLM"
	if r := s.ApplyListingAction(ctx, owner, store, "MLM2", crossSitePictures); r.State != "failed" || puts.Load() != 7 {
		t.Fatal(r, puts.Load())
	}
	run(18, "verify", "pending")
	picturesApplied.Store(true)
	run(18, "verify", "verified")
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", pictures); r.State != "verified" || puts.Load() != 7 {
		t.Fatal(r, puts.Load())
	}
	var refreshed []string
	if err := db.QueryRow(ctx, `SELECT array_agg(listing_id ORDER BY listing_id) FROM app.meli_order_listing_backfills WHERE store_id=$1`, store).Scan(&refreshed); err != nil ||
		len(refreshed) != 1 || refreshed[0] != "MLM2" {
		t.Fatal(refreshed, err)
	}

}

func TestListingActionDeletePostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	s.cfg.ListingActionsEnabled = true
	ctx := t.Context()
	var parent string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET read_only_protection=false,publication_enabled=true,access_token_expires_at=now()+interval '1 hour' WHERE id=$1 RETURNING seller_id`, store).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
    SELECT $1,'MLB','remote',v,jsonb_build_object('id',v,'site_id','MLB','seller_id',987654,'status','paused','user_product_id','MLBU1','siteless_user_product_id','U1') FROM unnest(ARRAY['MLB1','MLB2']) v`, store); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), "DELETE FROM app.meli_listing_actions WHERE store_id=$1", store)
	var puts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/marketplace/items/MLB1":
			state := `"status":"paused"`
			if puts.Load() > 0 {
				state = `"status":"closed","sub_status":["deleted"]`
			}
			fmt.Fprintf(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"user_product_id":"MLBU1","siteless_user_product_id":"U1","user_logistic_type":"remote",%s}`, state)
		case "/marketplace/user-products/U1/mapping":
			fmt.Fprintf(w, `[{"owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U1","site_items":[{"item_id":"MLB1","site_id":"MLB","logistic_type":"remote"},{"item_id":"MLB2","site_id":"MLB","logistic_type":"remote"}]}]`, parent)
		case "/global/user-products/U1":
			var b json.RawMessage
			if r.Method != "PUT" || json.NewDecoder(r.Body).Decode(&b) != nil || string(b) != `{"listing_sites":[{"deleted":true,"listing_id":"MLB1"}]}` {
				t.Error("unsafe delete", string(b))
			}
			puts.Add(1)
			fmt.Fprint(w, `{"id":"U1","success":true}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	s.apiURL = srv.URL
	a := ListingAction{Request: "12345678-1234-4000-8000-000000000001", Site: "MLB", Logistic: "remote", Kind: "delete", Confirm: "item"}
	if r := s.ApplyListingAction(ctx, owner, store, "MLB1", a); r.State != "failed" || puts.Load() != 0 {
		t.Fatal(r)
	}
	a.Confirm = "delete"
	for range 2 {
		if r := s.ApplyListingAction(ctx, owner, store, "MLB1", a); r.State != "verified" {
			t.Fatal(r)
		}
	}
	var statuses []string
	if e := db.QueryRow(ctx, `SELECT array_agg(details->>'status' ORDER BY listing_id) FROM app.meli_published_listings WHERE store_id=$1`, store).Scan(&statuses); e != nil || fmt.Sprint(statuses) != "[closed paused]" || puts.Load() != 1 {
		t.Fatal(statuses, e)
	}
}

// Omitted, null, or malformed gallery data is not proof of an empty gallery.
func TestListingActionRequiresObservedGallery(t *testing.T) {
	a := ListingAction{Kind: "pictures", Confirm: "shared", Pictures: []string{"new"}}
	for _, raw := range []string{"", "null", "{}", "[{}]", `[{"id":"one"},{"id":"one"}]`} {
		d := listingDetail{Pictures: json.RawMessage(raw)}
		if _, ok := actionPictures(d); ok {
			t.Fatalf("treated %q as an observed gallery", raw)
		}
		if _, err := a.payload(d); err == nil {
			t.Fatalf("accepted gallery replacement for %q", raw)
		}
	}
	if _, err := a.payload(listingDetail{Pictures: json.RawMessage("[]")}); err != nil {
		t.Fatalf("an explicitly empty gallery should be editable: %v", err)
	}
}

func TestListingActionScopedReceipt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   string
		body   string
		reject bool
	}{
		{"other warehouse failed", "stock", `{"id":"U1","locations":[{"store_id":"W2","network_node_id":"N2","success":false}]}`, false},
		{"single unknown node failed", "stock", `{"id":"U1","locations":[{"success":false}]}`, false},
		{"shared partial failure", "pictures", `{"id":"U1","errors":[{"code":5014}],"listing_sites":[{"id":"MLB1","success":true}]}`, false},
		{"site failure not shared rejection", "package", `{"id":"U1","listing_sites":[{"id":"MLB1","success":false}]}`, false},
		{"wrong item", "pause", `{"id":"U1","listing_sites":[{"id":"MLM2","success":false}]}`, false},
		{"contradictory ids", "pause", `{"id":"U1","listing_sites":[{"id":"MLM2","listing_id":"MLB1","success":false}]}`, false},
		{"duplicate target", "pause", `{"id":"U1","listing_sites":[{"id":"MLB1","success":true},{"id":"MLB1","success":false}]}`, false},
		{"definitive local rejection", "pause", `{"id":"U1","listing_sites":[{"id":"MLB1","success":false}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				w.WriteHeader(http.StatusPartialContent)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			s := &Service{apiURL: server.URL, client: server.Client()}
			a := ListingAction{Kind: tc.kind, Logistic: "remote", Warehouse: "W1", Node: "N1"}
			_, refusal, acknowledged := s.sendListingAction(t.Context(), "fixture", "U1", "MLB1", a, map[string]any{})
			if (refusal != "") != tc.reject || acknowledged || count.Load() != 1 {
				t.Fatalf("refusal=%q requests=%d", refusal, count.Load())
			}
		})
	}
}

func TestListingActionDispatchFencePostgres(t *testing.T) {
	t.Run("active PUT", func(t *testing.T) { testListingActionDispatchFencePostgres(t, false) })
	t.Run("disconnected response and delayed PUT", func(t *testing.T) { testListingActionDispatchFencePostgres(t, true) })
}

func testListingActionDispatchFencePostgres(t *testing.T, disconnect bool) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := t.Context()
	s.cfg.ListingActionsEnabled = true
	var parent string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET read_only_protection=false,publication_enabled=true,access_token_expires_at=now()+interval '1 hour' WHERE id=$1 RETURNING seller_id`, store).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
 VALUES($1,'MLB','remote','MLB1','{"id":"MLB1","site_id":"MLB","seller_id":987654,"status":"paused","user_product_id":"MLBU1","siteless_user_product_id":"U1"}')`, store); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), "DELETE FROM app.meli_listing_actions WHERE store_id=$1", store)

	entered, release, applied := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var puts, gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/marketplace/items/MLB1":
			gets.Add(1)
			fmt.Fprint(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"user_product_id":"MLBU1","siteless_user_product_id":"U1","user_logistic_type":"remote","status":"paused"}`)
		case "/marketplace/user-products/U1/mapping":
			fmt.Fprintf(w, `[{"owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U1","site_items":[{"item_id":"MLB1","site_id":"MLB","logistic_type":"remote"}]}]`, parent)
		case "/global/user-products/U1":
			if r.Method != http.MethodPut || puts.Add(1) != 1 {
				t.Error("unexpected or repeated dispatch")
				return
			}
			if disconnect {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close()
			}
			close(entered)
			<-release
			// Platform-side processing can outlive the client's socket.
			close(applied)
			if !disconnect {
				fmt.Fprint(w, `{"id":"U1","success":true}`)
			}
		default:
			t.Errorf("unexpected fixture route %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	a := ListingAction{Site: "MLB", Logistic: "remote", Confirm: "item", Kind: "pause", Request: "aaaaaaaa-1234-4000-8000-000000000001"}
	verify := a
	verify.Kind = "verify"
	b := a
	b.Kind, b.Request = "resume", "aaaaaaaa-1234-4000-8000-000000000002"
	done := make(chan ListingActionResult, 1)
	go func() { done <- s.ApplyListingAction(ctx, owner, store, "MLB1", a) }()
	var released, doneRead bool
	defer func() {
		if !released {
			close(release)
		}
		if !doneRead {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
	}()
	select {
	case <-entered:
	case early := <-done:
		doneRead = true
		released = true
		close(release)
		t.Fatalf("failed before PUT: %+v", early)
	case <-time.After(8 * time.Second):
		t.Fatal("original dispatch did not reach fixture")
	}
	if disconnect {
		select {
		case got := <-done:
			doneRead = true
			if got.State != "pending" {
				t.Fatalf("disconnected PUT incorrectly finalized: %+v", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("disconnected request did not return while platform still processing")
		}
	}
	before := gets.Load()
	if got := s.ApplyListingAction(ctx, owner, store, "MLB1", verify); got.State != "pending" || gets.Load() <= before {
		t.Fatalf("verification finalized before original PUT returned or skipped read-only check: %+v", got)
	}
	if got := s.ApplyListingAction(ctx, owner, store, "MLB1", b); got.State != "pending" || puts.Load() != 1 {
		t.Fatalf("competing write entered before original PUT returned: %+v", got)
	}
	close(release)
	released = true
	if disconnect {
		select {
		case <-applied:
		case <-time.After(5 * time.Second):
			t.Fatal("platform did not finish delayed processing")
		}
		if got := s.ApplyListingAction(ctx, owner, store, "MLB1", verify); got.State != "pending" || puts.Load() != 1 {
			t.Fatalf("delayed platform write has no authoritative receipt: %+v", got)
		}
		return
	}
	got := <-done
	doneRead = true
	if got.State != "verified" || puts.Load() != 1 {
		t.Fatalf("original write not resolved via read-back: %+v", got)
	}
	// Model an interrupted dispatcher/legacy pending receipt without an end marker.
	for _, phase := range []string{"registered", "unknown", "returned", ""} {
		if _, err := db.Exec(ctx, `UPDATE app.meli_listing_actions SET state='pending', created_at=now()-interval '1 day',
 input=CASE WHEN $2::text='' THEN input-'dispatch_phase' ELSE jsonb_set(input,'{dispatch_phase}',to_jsonb($2::text)) END
 WHERE request_id=$1`, a.Request, phase); err != nil {
			t.Fatal(err)
		}
		before = gets.Load()
		if got := s.ApplyListingAction(ctx, owner, store, "MLB1", verify); got.State != "pending" || gets.Load() <= before || puts.Load() != 1 {
			t.Fatalf("interrupted/legacy %q replayed or was falsely resolved: %+v", phase, got)
		}
	}
}

func TestListingActionAuthoritativeReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		status     int
		body       string
		ok         bool
	}{
		{"timeout", "pause", 504, `{"id":"U1","success":true}`, false},
		{"wrong UP", "pause", 200, `{"id":"U2","success":true}`, false},
		{"empty outcome", "pause", 200, `{"id":"U1"}`, false},
		{"error only is not a negative receipt", "pause", 200, `{"id":"U1","errors":[{"code":5014}]}`, false},
		{"scoped error only is not a negative receipt", "pause", 206, `{"id":"U1","listing_sites":[{"id":"MLB1","errors":[{"code":5014}]}]}`, false},
		{"task only partial response not site scoped", "pause", 206, `{"id":"U1","task_id":"task1"}`, false},
		{"unverified shared gallery fanout", "pictures", 200, `{"id":"U1","success":true,"listing_sites":[{"id":"MLB1","success":true},{"id":"MLM2","success":true}]}`, false},
		{"unverified multi-node stock response", "stock", 200, `{"id":"U1","success":true,"locations":[{"store_id":"W1","network_node_id":"N1","success":true},{"store_id":"W2","network_node_id":"N2","success":true}]}`, false},
		{"invalid JSON", "pause", 200, `{"id":"U1","success":true`, false},
		{"partial with no target", "pause", 206, `{"id":"U1","success":true}`, false},
		{"partial wrong item", "pause", 206, `{"id":"U1","listing_sites":[{"id":"MLM2","success":true}]}`, false},
		{"contradictory task", "pause", 200, `{"id":"U1","task_id":"t1","listing_sites":[{"id":"MLB1","task_id":"t2"}]}`, false},
		{"anonymous stock node", "stock", 200, `{"id":"U1","success":true,"locations":[{"success":true}]}`, false},
		{"wrong stock node", "stock", 200, `{"id":"U1","success":true,"locations":[{"store_id":"W1","network_node_id":"N9","success":true}]}`, false},
		{"exact stock node", "stock", 200, `{"id":"U1","success":true,"locations":[{"store_id":"W1","network_node_id":"N1","success":true}]}`, true},
		{"exact UP success", "pause", 200, `{"id":"U1","success":true}`, true},
		{"exact target task", "pause", 200, `{"id":"U1","listing_sites":[{"id":"MLB1","task_id":"task1"}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			s := &Service{apiURL: server.URL, client: server.Client()}
			a := ListingAction{Kind: tc.kind, Logistic: "remote", Warehouse: "W1", Node: "N1"}
			task, refusal, ok := s.sendListingAction(t.Context(), "fixture", "U1", "MLB1", a, map[string]any{})
			if refusal != "" || ok != tc.ok {
				t.Fatalf("task=%q refusal=%q acknowledged=%v", task, refusal, ok)
			}
		})
	}
}

func TestListingActionPreparedCancelPostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := t.Context()
	s.cfg.ListingActionsEnabled = true
	var parent string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET read_only_protection=false,publication_enabled=true,access_token_expires_at=now()+interval '1 hour' WHERE id=$1 RETURNING seller_id`, store).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
 VALUES($1,'MLB','remote','MLB1','{"id":"MLB1","site_id":"MLB","seller_id":987654,"status":"active","user_product_id":"MLBU1","siteless_user_product_id":"U1","pictures":[{"id":"one"}]}')`, store); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), "DELETE FROM app.meli_listing_actions WHERE store_id=$1", store)
	entered, release := make(chan struct{}), make(chan struct{})
	var gets, puts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/marketplace/items/MLB1":
			if gets.Add(1) == 2 {
				// The original caller reserved the row and is rechecking the
				// gallery. It has not yet acquired permission to send the PUT.
				close(entered)
				<-release
			}
			pictures := `[{"id":"one"}]`
			if puts.Load() == 1 {
				pictures = `[{"id":"two"}]`
			}
			fmt.Fprintf(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"user_product_id":"MLBU1","siteless_user_product_id":"U1","user_logistic_type":"remote","status":"active","pictures":%s}`, pictures)
		case "/marketplace/user-products/U1/mapping":
			fmt.Fprintf(w, `[{"owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U1","site_items":[{"item_id":"MLB1","site_id":"MLB","logistic_type":"remote"}]}]`, parent)
		case "/global/user-products/U1":
			if r.Method != http.MethodPut || puts.Add(1) != 1 || r.Header.Get("X-Request-ID") != "bbbbbbbb-1234-4000-8000-000000000002" {
				t.Error("canceled caller or repeated dispatch reached platform")
				return
			}
			fmt.Fprint(w, `{"id":"U1","success":true}`)
		default:
			t.Errorf("unexpected fixture route %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	a := ListingAction{Site: "MLB", Logistic: "remote", Confirm: "shared", Kind: "pictures", Request: "bbbbbbbb-1234-4000-8000-000000000001", Original: []string{"one"}, Pictures: []string{"two"}}
	verify := a
	verify.Kind = "verify"
	done := make(chan ListingActionResult, 1)
	go func() { done <- s.ApplyListingAction(ctx, owner, store, "MLB1", a) }()
	var released, doneRead bool
	defer func() {
		if !released {
			close(release)
		}
		if !doneRead {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
	}()
	select {
	case <-entered:
	case early := <-done:
		doneRead = true
		t.Fatalf("failed before pre-dispatch read: %+v", early)
	case <-time.After(8 * time.Second):
		t.Fatal("pre-dispatch read did not reach fixture")
	}
	var phase, state, actor, reason string
	var recovered bool
	if err := db.QueryRow(ctx, `SELECT input->>'dispatch_phase' FROM app.meli_listing_actions WHERE request_id=$1`, a.Request).Scan(&phase); err != nil || phase != "prepared" {
		t.Fatalf("unexpected permission before dispatch: phase=%s err=%v", phase, err)
	}
	if got := s.ApplyListingAction(ctx, "bbbbbbbb-1234-4000-8000-000000000099", store, "MLB1", verify); got.State != "failed" {
		t.Fatalf("another owner recovered receipt: %+v", got)
	}
	if got := s.ApplyListingAction(ctx, owner, store, "MLB1", verify); got.State != "rejected" || puts.Load() != 0 || gets.Load() != 2 {
		t.Fatalf("proved unconsumed permit was not cancelled atomically: %+v", got)
	}
	if err := db.QueryRow(ctx, `SELECT state,input->>'dispatch_phase',input->>'recovered_by',input->>'recovery_reason',input ? 'recovered_at'
 FROM app.meli_listing_actions WHERE request_id=$1`, a.Request).Scan(&state, &phase, &actor, &reason, &recovered); err != nil || state != "rejected" || phase != "not_dispatched" || actor != owner || reason != "pre_dispatch_cancelled" || !recovered {
		t.Fatalf("missing exact owner-bound cancellation audit: state=%s phase=%s actor=%s reason=%s recovered=%v err=%v", state, phase, actor, reason, recovered, err)
	}
	close(release)
	released = true
	select {
	case got := <-done:
		doneRead = true
		if got.State != "pending" || puts.Load() != 0 {
			t.Fatalf("original caller escaped cancelled permit: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("original caller did not settle after cancellation")
	}
	if got := s.ApplyListingAction(ctx, owner, store, "MLB1", verify); got.State != "rejected" || puts.Load() != 0 {
		t.Fatalf("cancel audit not recoverable: %+v", got)
	}
	b := a
	b.Request = "bbbbbbbb-1234-4000-8000-000000000002"
	if got := s.ApplyListingAction(ctx, owner, store, "MLB1", b); got.State != "verified" || puts.Load() != 1 {
		t.Fatalf("new confirmed request did not proceed: %+v", got)
	}
}

func TestListingActionTaskScope(t *testing.T) {
	for _, tc := range []struct {
		name, kind, confirm, products string
		known, reject, warning        bool
	}{
		{"unique site target", "pause", "item", `[{"id":"MLBU1","status":"succeeded"}]`, true, false, false},
		{"unique global target", "pause", "item", `[{"id":"U1","status":"succeeded"}]`, true, false, false},
		{"same target contradictory", "pause", "item", `[{"id":"U1","status":"succeeded"},{"id":"U1","status":"failed"}]`, false, false, false},
		{"same target aliases contradictory", "pause", "item", `[{"id":"U1","status":"succeeded"},{"id":"MLBU1","status":"failed"}]`, false, false, false},
		{"duplicate sibling", "pause", "item", `[{"id":"U1","status":"succeeded"},{"id":"U2","status":"succeeded"},{"id":"U2","status":"succeeded"}]`, false, false, false},
		{"wrong target", "pause", "item", `[{"id":"U9","status":"succeeded"}]`, false, false, false},
		{"nonfinal sibling", "pause", "item", `[{"id":"U1","status":"failed"},{"id":"U9","status":"processing"}]`, false, false, false},
		{"unique exact rejection", "pause", "item", `[{"id":"U1","status":"failed"}]`, true, true, false},
		{"unrelated failure for single site", "pause", "item", `[{"id":"U1","status":"succeeded"},{"id":"U2","status":"failed"}]`, true, false, true},
		{"shared mixed failure", "pictures", "shared", `[{"id":"U1","status":"succeeded"},{"id":"U2","status":"failed"}]`, false, false, true},
		{"shared target failure", "stock", "shared", `[{"id":"U1","status":"failed"},{"id":"U2","status":"succeeded"}]`, false, false, true},
		{"family mixed failure", "title", "family:1", `[{"id":"U1","status":"succeeded"},{"id":"U2","status":"failed"}]`, false, false, true},
		{"unique shared success", "pictures", "shared", `[{"id":"U1","status":"succeeded"},{"id":"U2","status":"succeeded"}]`, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var products []listingActionTaskProduct
			if err := json.Unmarshal([]byte(tc.products), &products); err != nil {
				t.Fatal(err)
			}
			warning, refusal, known := listingActionTaskOutcome(products, "U1", "MLBU1", ListingAction{Kind: tc.kind, Confirm: tc.confirm})
			if known != tc.known || (refusal != "") != tc.reject || (warning != "") != tc.warning {
				t.Fatalf("known=%v refusal=%q warning=%q", known, refusal, warning)
			}
		})
	}
}
