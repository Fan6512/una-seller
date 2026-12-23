package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestPublishedListingDraftImportPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cs, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	db := cs.DB
	defer db.Close()
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var owner, other, store, secondStore string
	for _, id := range []*string{&owner, &other} {
		if err = db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		clean, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		for _, id := range []string{owner, other} {
			for _, q := range []string{"DELETE FROM app.own_products WHERE owner_user_id=$1::uuid", "DELETE FROM app.meli_store_connections WHERE owner_user_id=$1::uuid", "DELETE FROM app.users WHERE id=$1::uuid"} {
				if _, e := db.Exec(clean, q, id); e != nil {
					t.Error(e)
				}
			}
		}
	}()
	key := base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	cipher, err := meli.NewTokenCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []*string{&store, &secondStore} {
		seller := []string{"678901", "678902"}[i]
		access, err := cipher.Seal("synthetic-"+seller, []byte("meli|"+owner+"|"+seller+"|access"))
		if err != nil {
			t.Fatal(err)
		}
		if err = db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status,read_only_protection,publication_enabled)
   VALUES($1::uuid,$2,'connected',$3,$3,now()+interval '1 hour','[{"user_id":678903,"site_id":"MLB","logistic_type":"remote"},{"user_id":678904,"site_id":"MLM","logistic_type":"remote"}]'::jsonb,'verified',true,false) RETURNING id::text`, owner, seller, access).Scan(id); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET display_name=$2,nickname=$3 WHERE id=$1::uuid", *id, []string{"Source shop", ""}[i], []string{"Nickname A", "Nickname B"}[i]); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
   VALUES ($1::uuid,'MLB','remote','MLB1','{"id":"MLB1","site_id":"MLB","seller_id":678903,"partial":true,"title":"Source title","description":"Cached raw description","category_id":"MLB123","price":123.45,"currency_id":"BRL","available_quantity":7,"pictures":[{"id":"PIC","secure_url":"https://example.invalid/pic.jpg"}],"attributes":[{"id":"BRAND","value_name":"Example"}],"variations":[{"id":99,"seller_custom_field":"SKU1","attribute_combinations":[{"id":"COLOR","value_name":"Black"}]}]}'::jsonb),
   ($1::uuid,'MLM','remote','MLM2','{"id":"MLM2","site_id":"MLM","seller_id":678904,"partial":true}'::jsonb),
   ($1::uuid,'MLB','remote','MLB3','{"id":"MLB3","site_id":"MLB","seller_id":999999}'::jsonb),
   ($1::uuid,'MLB','remote','MLB5','{"id":"MLB5","site_id":"MLB","seller_id":678903}'::jsonb),
   ($1::uuid,'MLB','remote','MLB6','{"id":"MLB6","site_id":"MLB","seller_id":678903}'::jsonb),
   ($1::uuid,'MLB','remote','MLB7','{"id":"MLB7","site_id":"MLB","seller_id":678903}'::jsonb),
   ($1::uuid,'MLB','remote','MLB8','{"id":"MLB8","site_id":"MLB","seller_id":678903}'::jsonb),
   ($1::uuid,'MLB','remote','MLB9','{"id":"MLB9","site_id":"MLB","seller_id":678903}'::jsonb),
   ($1::uuid,'MLB','remote','MLB10','{"id":"MLB10","site_id":"MLB","seller_id":678903}'::jsonb),
   ($1::uuid,'MLB','remote','MLB4','{"id":"MLB4","site_id":"MLB","seller_id":678903}'::jsonb)`, *id); err != nil {
			t.Fatal(err)
		}
	}
	var reads, posts atomic.Int32
	service, err := meli.NewService(db, meli.Config{ClientID: "synthetic", ClientSecret: "synthetic", RedirectURI: "https://example.invalid" + meli.CallbackPath,
		TokenEncryptionKey: key, HTTPClient: &http.Client{Transport: listingTestTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet {
				posts.Add(1)
				return nil, context.Canceled
			}
			reads.Add(1)
			parent := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer synthetic-")
			if parent != "678901" && parent != "678902" {
				t.Errorf("wrong bearer")
				return nil, context.Canceled
			}
			status, body := 200, ""
			switch req.URL.Path {
			case "/marketplace/items/MLB1":
				body = `{"id":"MLB1","site_id":"MLB","seller_id":678903,"user_logistic_type":"remote","title":"Source title","category_id":"MLB123","cbt_item_id":"CBT1","price":123.45,"currency_id":"BRL","available_quantity":7,"pictures":[{"id":"PIC","secure_url":"https://example.invalid/pic.jpg"}],"attributes":[{"id":"BRAND","value_name":"Example"},{"id":"PACKAGE_WEIGHT","value_name":"0.2 kg"},{"id":"PACKAGE_LENGTH","value_name":"10 cm"},{"id":"PACKAGE_WIDTH","value_name":"8 cm"},{"id":"PACKAGE_HEIGHT","value_name":"4 cm"}],"variations":[{"id":99,"seller_custom_field":"SKU1","attribute_combinations":[{"id":"COLOR","value_name":"Black"}],"picture_ids":["PIC"]}]}`
			case "/marketplace/items/CBT1":
				body = fmt.Sprintf(`{"id":"CBT1","site_id":"CBT","seller_id":%s,"category_id":"CBT416197","variations":[]}`, parent)
			case "/marketplace/items/CBT1/description":
				if req.URL.Query().Get("site_id") != "MLB" || req.URL.Query().Get("logistic_type") != "remote" {
					t.Error("wrong description scope")
				}
				body = `{"plain_text":"Original source details","translated_plain_text":"Descrição certa"}`
			case "/marketplace/items/MLB4":
				body = `{"id":"MLB4","site_id":"MLB","seller_id":678903,"user_logistic_type":"remote","title":"Selected site title","category_id":"MLB123","cbt_item_id":"CBT4","siteless_user_product_id":"U4","price":24,"currency_id":"BRL","pictures":[{"id":"PIC","secure_url":"https://example.invalid/up.jpg"}],"attributes":[]}`
			case "/marketplace/items/CBT4":
				body = fmt.Sprintf(`{"id":"CBT4","site_id":"CBT","seller_id":%s,"category_id":"CBT416197","siteless_user_product_id":"U4","variations":[]}`, parent)
			case "/user-products/U4":
				body = fmt.Sprintf(`{"id":"U4","user_id":%s,"family_id":44,"family_name":"Verified English family title","category_id":"CBT416197","locale":"en-US","attributes":[{"id":"SELLER_SKU","value_name":"SELECTED-SKU"},{"id":"PACKAGE_WEIGHT","value_name":"150 g"},{"id":"PACKAGE_LENGTH","value_name":"5 cm"},{"id":"PACKAGE_WIDTH","value_name":"6 cm"},{"id":"PACKAGE_HEIGHT","value_name":"7 cm"}]}`, parent)
			case "/marketplace/items/CBT4/description":
				body = `{"translated_plain_text":"Detalhes confirmados"}`
			case "/marketplace/items/MLB5":
				body = `{"id":"MLB5","site_id":"MLB","seller_id":999999}`
			case "/marketplace/items/MLB6":
				// The import must release its store lock before this provider
				// boundary; after a pause it may not persist a new draft.
				if _, e := db.Exec(req.Context(), "UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1::uuid", store); e != nil {
					t.Error(e)
					return nil, e
				}
				body = `{"id":"MLB6","site_id":"MLB","seller_id":678903,"user_logistic_type":"remote","title":"In flight"}`
			case "/marketplace/items/MLB7", "/marketplace/items/MLB8":
				// Simulate revocation or changed site mapping during the first
				// dispatched GET. The next GET must not reach this transport.
				q := "UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1::uuid"
				if strings.HasSuffix(req.URL.Path, "8") {
					q = `UPDATE app.meli_store_connections SET marketplaces='[{"user_id":999999,"site_id":"MLB","logistic_type":"remote"},{"user_id":678904,"site_id":"MLM","logistic_type":"remote"}]'::jsonb WHERE id=$1::uuid`
				}
				if _, e := db.Exec(req.Context(), q, store); e != nil {
					t.Error(e)
					return nil, e
				}
				item := strings.TrimPrefix(req.URL.Path, "/marketplace/items/")
				body = fmt.Sprintf(`{"id":%q,"site_id":"MLB","seller_id":678903,"user_logistic_type":"remote","cbt_item_id":"CBT7","title":"In flight"}`, item)
			case "/marketplace/items/MLB9":
				body = `{"id":"MLB9","site_id":"MLB","seller_id":678903,"user_logistic_type":"remote","cbt_item_id":"CBT9"}`
			case "/marketplace/items/CBT9":
				body = `{"id":"CBT9","seller_id":999999}`
			case "/marketplace/items/MLB10":
				body = `{"id":"MLB10","site_id":"MLB","seller_id":678903,"user_logistic_type":"remote","cbt_item_id":"CBT10","siteless_user_product_id":"U10"}`
			case "/marketplace/items/CBT10":
				body = fmt.Sprintf(`{"id":"CBT10","site_id":"CBT","seller_id":%s,"siteless_user_product_id":"U10"}`, parent)
			case "/user-products/U10":
				body = `{"id":"U10","user_id":999999}`
			case "/marketplace/items/MLM2", "/items/MLM2/description":
				status, body = 404, `{"error":"not_found"}`
			default:
				t.Errorf("unexpected GET %s", req.URL.Path)
				status, body = 404, `{}`
			}
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		})}})
	if err != nil {
		t.Fatal(err)
	}
	h := HandlerWithCollections(cs, stubVerifier{id: owner}, service)
	call := func(handler http.Handler, method, path, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		result := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &result)
		return w.Code, result
	}
	path := func(store, id string) string {
		return "/api/v1/stores/" + store + "/published-listings/" + id + "/import-draft"
	}
	body := `{"site_id":"MLB","logistic_type":"remote"}`
	url := path(store, "MLB1")
	if status, _ := call(h, "GET", url, body); status != 405 {
		t.Fatalf("GET: %d", status)
	}
	if status, result := call(h, "POST", url, `{"site_id":"MLB","logistic_type":"remote","title":"fake"}`); status != 400 || result["error"] != "listing_import_identity" || result["code"] != result["error"] {
		t.Fatalf("unknown field: %d %v", status, result)
	}
	if status, result := call(h, "POST", path("not-a-uuid", "MLB1"), body); status != 400 || result["error"] != "listing_import_identity" || result["code"] != result["error"] {
		t.Fatalf("invalid UUID: %d %v", status, result)
	}
	otherHandler := HandlerWithCollections(cs, stubVerifier{id: other}, service)
	if status, _ := call(otherHandler, "POST", url, body); status != 404 {
		t.Fatalf("cross owner: %d", status)
	}
	if status, _ := call(h, "POST", path(store, "MLB3"), body); status != 404 {
		t.Fatalf("wrong seller: %d", status)
	}
	var wg sync.WaitGroup
	results := make([]struct {
		status int
		data   map[string]any
	}, 2)
	for i := range results {
		wg.Add(1)
		go func(i int) { defer wg.Done(); results[i].status, results[i].data = call(h, "POST", url, body) }(i)
	}
	wg.Wait()
	id, _ := results[0].data["product_id"].(string)
	if id == "" || results[0].status != 200 || results[1].status != 200 || results[1].data["product_id"] != id || results[0].data["created"] == results[1].data["created"] {
		t.Fatalf("concurrent results: %+v", results)
	}
	p, err := cs.GetOwnProduct(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Source title" || p.Price != nil || p.Currency != nil || p.ListingFields.CategoryID != "CBT416197" || p.ListingFields.Titles.Preferred() != "" ||
		p.PublishedListingSource == nil || p.PublishedListingSource.ListingID != "MLB1" || p.PublishedListingSource.StoreName != "Source shop" || p.PublishedListingSource.SourcePrice != "123.45" ||
		len(p.Images) != 1 || len(p.PublishedListingSource.SourceImages) != 1 || p.ListingFields.WeightG != "200" || p.ListingFields.LengthCM != "10" || p.Description != "Original source details" || p.ListingFields.Descriptions == nil || p.ListingFields.Descriptions.Portuguese != "Descrição certa" || p.PublishedListingSource.OfficialReads != 3 || p.ManagedCopyImages || p.ListingFields.Variants == nil || len(*p.ListingFields.Variants) != 1 || len((*p.ListingFields.Variants)[0].ImageURLs) != 1 {
		t.Fatalf("imported product projection: %+v", p)
	}
	if _, err = cs.UpdateOwnProduct(ctx, owner, id, collections.OwnProductEdit{Title: "My edit", Notes: "Preserve", ExpectedRevision: p.Revision}); err != nil {
		t.Fatal(err)
	}
	beforeReplay := reads.Load()
	if status, result := call(h, "POST", url, body); status != 200 || result["product_id"] != id || result["created"] != false {
		t.Fatalf("replay %d %v", status, result)
	}
	if status, result := call(h, "POST", path(strings.ToUpper(store), "MLB1"), body); status != 200 || result["product_id"] != id || result["created"] != false {
		t.Fatalf("canonical UUID replay %d %v", status, result)
	}
	if beforeReplay != reads.Load() {
		t.Fatalf("already imported draft read provider again: %d→%d", beforeReplay, reads.Load())
	}
	p, err = cs.GetOwnProduct(ctx, owner, id)
	if err != nil || p.Title != "My edit" || p.Notes != "Preserve" || p.Revision != 2 {
		t.Fatalf("manual edit overwritten: %+v %v", p, err)
	}
	if status, result := call(h, "POST", path(secondStore, "MLB1"), body); status != 200 || result["product_id"] == id {
		t.Fatalf("separate store %d %v", status, result)
	} else {
		second, err := cs.GetOwnProduct(ctx, owner, result["product_id"].(string))
		if err != nil || second.PublishedListingSource == nil || second.PublishedListingSource.StoreName != "Nickname B" {
			t.Fatalf("nickname fallback: %+v %v", second, err)
		}
		if _, err = cs.GetOwnProduct(ctx, other, second.ID); err != collections.ErrNotFound {
			t.Fatalf("cross owner product detail: %v", err)
		}
		if _, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET nickname=NULL WHERE id=$1::uuid", secondStore); err != nil {
			t.Fatal(err)
		}
		second, err = cs.GetOwnProduct(ctx, owner, second.ID)
		if err != nil || second.PublishedListingSource == nil || second.PublishedListingSource.StoreName != "" {
			t.Fatalf("missing shop name should not fabricate: %+v %v", second, err)
		}
	}
	if status, result := call(h, "POST", path(store, "MLM2"), `{"site_id":"MLM","logistic_type":"remote"}`); status != 200 || result["product_id"] == id {
		t.Fatalf("incomplete draft %d %v", status, result)
	}
	if status, result := call(h, "POST", path(store, "MLB5"), body); status != 400 || result["code"] != "listing_import_identity" {
		t.Fatalf("provider identity mismatch %d %v", status, result)
	}
	if status, result := call(h, "POST", path(store, "MLB6"), body); status != 409 || result["code"] != "store_operations_paused" {
		t.Fatalf("pause during provider read %d %v", status, result)
	}
	if _, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET operations_enabled=true WHERE id=$1::uuid", store); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		item    string
		restore string
	}{
		{"MLB7", "UPDATE app.meli_store_connections SET status='connected' WHERE id=$1::uuid"},
		{"MLB8", `UPDATE app.meli_store_connections SET marketplaces='[{"user_id":678903,"site_id":"MLB","logistic_type":"remote"},{"user_id":678904,"site_id":"MLM","logistic_type":"remote"}]'::jsonb WHERE id=$1::uuid`},
	} {
		before := reads.Load()
		if status, result := call(h, "POST", path(store, tc.item), body); status != 403 || result["code"] != "listing_import_unverified" || reads.Load()-before != 1 {
			t.Fatalf("revoked %s: %d %v dispatched=%d", tc.item, status, result, reads.Load()-before)
		}
		if _, err = db.Exec(ctx, tc.restore, store); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		item  string
		reads int32
	}{{"MLB9", 2}, {"MLB10", 3}} {
		before := reads.Load()
		if status, result := call(h, "POST", path(store, tc.item), body); status != 400 || result["code"] != "listing_import_identity" || reads.Load()-before != tc.reads {
			t.Fatalf("identity contradicts %s with missing fields: %d %v dispatched=%d", tc.item, status, result, reads.Load()-before)
		}
	}
	beforeUP := reads.Load()
	if status, result := call(h, "POST", path(store, "MLB4"), body); status != 200 {
		t.Fatalf("selected UP import %d %v", status, result)
	} else {
		product, err := cs.GetOwnProduct(ctx, owner, result["product_id"].(string))
		if err != nil || product.PublishedListingSource == nil || !product.PublishedListingSource.SelectedUPOnly || product.PublishedListingSource.OfficialReads != 4 ||
			product.ListingFields.Titles.English != "Verified English family title" || product.ListingFields.SellerSKU != "SELECTED-SKU" ||
			product.ListingFields.WeightG != "150" || product.ListingFields.Descriptions == nil || product.ListingFields.Descriptions.Portuguese != "Detalhes confirmados" ||
			reads.Load()-beforeUP != 4 || len(product.Images) != 1 {
			t.Fatalf("selected UP projection %+v %v calls=%d", product, err, reads.Load()-beforeUP)
		}
	}
	if _, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1::uuid", store); err != nil {
		t.Fatal(err)
	}
	if status, result := call(h, "POST", url, body); status != 409 || result["code"] != "store_operations_paused" {
		t.Fatalf("paused import %d %v", status, result)
	}
	var count, tasks int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid", owner).Scan(&count); err != nil || count != 4 {
		t.Fatalf("draft count %d %v", count, err)
	}
	if err = db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid", owner).Scan(&tasks); err != nil || tasks != 0 {
		t.Fatalf("Worker task count %d %v", tasks, err)
	}
	var originalTitle string
	if err = db.QueryRow(ctx, "SELECT details->>'title' FROM app.meli_published_listings WHERE store_id=$1::uuid AND listing_id='MLB1'", store).Scan(&originalTitle); err != nil || originalTitle != "Source title" || posts.Load() != 0 {
		t.Fatalf("source changed or provider invoked: %s %d %v", originalTitle, posts.Load(), err)
	}
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
}
