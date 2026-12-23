package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	for i, id := range []*string{&store, &secondStore} {
		seller := []string{"678901", "678902"}[i]
		if err = db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status,read_only_protection,publication_enabled)
   VALUES($1::uuid,$2,'connected',decode('01','hex'),decode('02','hex'),now()+interval '1 hour','[{"user_id":678903,"site_id":"MLB","logistic_type":"remote"},{"user_id":678904,"site_id":"MLM","logistic_type":"remote"}]'::jsonb,'verified',true,false) RETURNING id::text`, owner, seller).Scan(id); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
   VALUES ($1::uuid,'MLB','remote','MLB1','{"id":"MLB1","site_id":"MLB","seller_id":678903,"partial":true,"title":"Source title","category_id":"MLB123","price":123.45,"currency_id":"BRL","available_quantity":7,"pictures":[{"id":"PIC","secure_url":"https://example.invalid/pic.jpg"}],"attributes":[{"id":"BRAND","value_name":"Example"}],"variations":[{"id":99,"seller_custom_field":"SKU1","attribute_combinations":[{"id":"COLOR","value_name":"Black"}]}]}'::jsonb),
   ($1::uuid,'MLM','remote','MLM2','{"id":"MLM2","site_id":"MLM","seller_id":678904,"partial":true}'::jsonb),
   ($1::uuid,'MLB','remote','MLB3','{"id":"MLB3","site_id":"MLB","seller_id":999999}'::jsonb)`, *id); err != nil {
			t.Fatal(err)
		}
	}
	var outgoing atomic.Int32
	service, err := meli.NewService(db, meli.Config{ClientID: "synthetic", ClientSecret: "synthetic", RedirectURI: "https://example.invalid" + meli.CallbackPath,
		TokenEncryptionKey: base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901")),
		HTTPClient:         &http.Client{Transport: listingTestTransport(func(*http.Request) (*http.Response, error) { outgoing.Add(1); return nil, context.Canceled })}})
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
	if status, _ := call(h, "POST", url, `{"site_id":"MLB","logistic_type":"remote","title":"fake"}`); status != 400 {
		t.Fatalf("unknown field: %d", status)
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
	if p.Title != "Source title" || p.Price != nil || p.Currency != nil || p.ListingFields.CategoryID != "" || p.ListingFields.Titles.Preferred() != "" ||
		p.PublishedListingSource == nil || p.PublishedListingSource.ListingID != "MLB1" || p.PublishedListingSource.SourcePrice != "123.45" ||
		len(p.Images) != 0 || len(p.PublishedListingSource.SourceImages) != 1 || p.ManagedCopyImages || p.ListingFields.Variants == nil || len(*p.ListingFields.Variants) != 1 {
		t.Fatalf("imported product projection: %+v", p)
	}
	if _, err = cs.UpdateOwnProduct(ctx, owner, id, collections.OwnProductEdit{Title: "My edit", Notes: "Preserve", ExpectedRevision: p.Revision}); err != nil {
		t.Fatal(err)
	}
	if status, result := call(h, "POST", url, body); status != 200 || result["product_id"] != id || result["created"] != false {
		t.Fatalf("replay %d %v", status, result)
	}
	if status, result := call(h, "POST", path(strings.ToUpper(store), "MLB1"), body); status != 200 || result["product_id"] != id || result["created"] != false {
		t.Fatalf("canonical UUID replay %d %v", status, result)
	}
	p, err = cs.GetOwnProduct(ctx, owner, id)
	if err != nil || p.Title != "My edit" || p.Notes != "Preserve" || p.Revision != 2 {
		t.Fatalf("manual edit overwritten: %+v %v", p, err)
	}
	if status, result := call(h, "POST", path(secondStore, "MLB1"), body); status != 200 || result["product_id"] == id {
		t.Fatalf("separate store %d %v", status, result)
	}
	if status, result := call(h, "POST", path(store, "MLM2"), `{"site_id":"MLM","logistic_type":"remote"}`); status != 200 || result["product_id"] == id {
		t.Fatalf("incomplete draft %d %v", status, result)
	}
	if _, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1::uuid", store); err != nil {
		t.Fatal(err)
	}
	if status, result := call(h, "POST", url, body); status != 409 || result["code"] != "store_operations_paused" {
		t.Fatalf("paused import %d %v", status, result)
	}
	var count, tasks int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid", owner).Scan(&count); err != nil || count != 3 {
		t.Fatalf("draft count %d %v", count, err)
	}
	if err = db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid", owner).Scan(&tasks); err != nil || tasks != 0 {
		t.Fatalf("Worker task count %d %v", tasks, err)
	}
	var originalTitle string
	if err = db.QueryRow(ctx, "SELECT details->>'title' FROM app.meli_published_listings WHERE store_id=$1::uuid AND listing_id='MLB1'", store).Scan(&originalTitle); err != nil || originalTitle != "Source title" || outgoing.Load() != 0 {
		t.Fatalf("source changed or provider invoked: %s %d %v", originalTitle, outgoing.Load(), err)
	}
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
}
