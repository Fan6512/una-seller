package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestStoreSiteVisibilityHTTP(t *testing.T) {
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: "c32d2ac6-1582-44c3-9457-d1b6b3658e9e"}, &meli.Service{})
	const path = "/api/v1/account/store-site-visibility"
	for _, tc := range []struct {
		method, origin, body string
		auth                 bool
		want                 int
	}{
		{"OPTIONS", "http://tauri.localhost", "", false, 204},
		{"OPTIONS", "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "", false, 403},
		{"GET", "", "", false, 401},
		{"PUT", "", "{}", false, 401},
		{"POST", "", "{}", true, 405},
		{"PUT", "", `{"store_id":"x","site_id":"MLB"}`, true, 400},
		{"PUT", "", `{"store_id":"x","site_id":"MLB","visible":false}`, true, 400},
		{"PUT", "", `{"store_id":"c32d2ac6-1582-44c3-9457-d1b6b3658e9e","site_id":"MLB","visible":false,"owner_user_id":"x"}`, true, 400},
		{"PUT", "", `{"store_id":"c32d2ac6-1582-44c3-9457-d1b6b3658e9e","site_id":"MLB","visible":false}{}`, true, 400},
	} {
		r := httptest.NewRequest(tc.method, path, strings.NewReader(tc.body))
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Access-Control-Request-Method", "PUT")
		}
		if tc.auth {
			r.Header.Set("Authorization", "Bearer fixture")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s %s %s: got %d want %d", tc.method, tc.origin, tc.body, w.Code, tc.want)
		}
		if tc.want == 204 && !strings.Contains(w.Header().Get("Access-Control-Allow-Methods"), "PUT") {
			t.Fatal("desktop preflight must allow PUT")
		}
	}
}

func TestStoreSiteVisibilityHTTPPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PostgreSQL integration requires TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var owner, store string
	if err := db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	defer func() {
		clean, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if _, err := db.Exec(clean, "DELETE FROM app.meli_store_connections WHERE owner_user_id=$1::uuid", owner); err != nil {
			t.Errorf("clean test store: %v", err)
		}
		if _, err := db.Exec(clean, "DELETE FROM app.users WHERE id=$1::uuid", owner); err != nil {
			t.Errorf("clean test owner: %v", err)
		}
	}()
	if err := db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,marketplaces,marketplaces_status,status)
VALUES ($1,gen_random_uuid()::text,'[{"site_id":"MLB"}]'::jsonb,'verified','disconnected') RETURNING id::text`, owner).Scan(&store); err != nil {
		t.Fatal(err)
	}
	svc, err := meli.NewService(db, meli.Config{ClientID: "fixture", ClientSecret: "fixture",
		RedirectURI: "https://example.invalid" + meli.CallbackPath, TokenEncryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: owner}, svc)
	roundTrip := func(method, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/account/store-site-visibility", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer fixture")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s status=%d cache=%q body=%s", method, w.Code, w.Header().Get("Cache-Control"), w.Body)
		}
		return w
	}
	list := func(want ...meli.HiddenStoreSite) {
		t.Helper()
		w := roundTrip(http.MethodGet, "")
		var got struct {
			Items []meli.HiddenStoreSite `json:"items"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Items == nil || !slices.Equal(got.Items, want) {
			t.Fatalf("GET contract: %q, %v", w.Body, err)
		}
	}
	write := func(visible bool) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"store_id": store, "site_id": "MLB", "visible": visible})
		w := roundTrip(http.MethodPut, string(body))
		var got struct {
			Visible *bool `json:"visible"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Visible == nil || *got.Visible != visible {
			t.Fatalf("PUT contract: %q, %v", w.Body, err)
		}
	}
	list()
	write(false)
	list(meli.HiddenStoreSite{StoreID: store, SiteID: "MLB"})
	write(true)
	list()
	t.Run("publication rules", func(t *testing.T) {
		const body = `{"revision":0,"rules":{"title":{"prefix_on":true,"prefix":"Sport"},"es":{"suffix_on":true,"suffix":"Azul"}}}`
		call := func(handler http.Handler, method, body string, status int) string {
			t.Helper()
			req := httptest.NewRequest(method, "/api/v1/account/publication-rules?store_id="+store, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer fixture")
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("publication settings %d: %s", w.Code, w.Body)
			}
			return w.Body.String()
		}
		call(h, "PUT", body, 409)
		if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status='connected',access_token_ciphertext='x',refresh_token_ciphertext='y',access_token_expires_at=now()+interval '1 hour' WHERE id=$1`, store); err != nil {
			t.Fatal(err)
		}
		call(h, "PUT", `{"rules":{"replace":true}}`, 400)
		call(h, "PUT", `{"rules":{"stock_override":10}}`, 400)
		call(h, "PUT", body+"{}", 400)
		call(h, "PUT", body, 200)
		call(h, "PUT", body, 409)
		other := HandlerWithCollections(&collections.Store{}, stubVerifier{id: "9f25a96b-321b-411b-bc4a-99fa9c65bf42"}, svc)
		call(other, "GET", "", 409)
		call(other, "PUT", strings.Replace(body, "revision\":0", "revision\":1", 1), 409)
		var got meli.StorePublicationRules
		if err := json.Unmarshal([]byte(call(h, "GET", "", 200)), &got); err != nil || got.Revision != 1 || got.Rules == nil || got.Rules.Title.Prefix != "Sport" || got.Rules.Spanish.Suffix != "Azul" {
			t.Fatalf("rules readback %v: %+v", err, got)
		}
		if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status='disconnected',access_token_ciphertext=NULL,refresh_token_ciphertext=NULL,access_token_expires_at=NULL WHERE id=$1`, store); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("operation settings owner scope and independent assignment", func(t *testing.T) {
		put := func(handler http.Handler, setting string, enabled bool, wantStatus int, want meli.StoreOperationSettings) {
			t.Helper()
			data, _ := json.Marshal(map[string]any{"store_id": store, "setting": setting, "enabled": enabled})
			r := httptest.NewRequest(http.MethodPut, "/api/v1/account/store-operation-settings", strings.NewReader(string(data)))
			r.Header.Set("Authorization", "Bearer fixture")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != wantStatus {
				t.Fatalf("operation setting HTTP %d want %d: %s", w.Code, wantStatus, w.Body)
			}
			if wantStatus == 200 {
				var got meli.StoreOperationSettings
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got != want || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("operation setting receipt: %+v %v", got, err)
				}
			}
		}
		put(h, "messages", false, 200, meli.StoreOperationSettings{OperationsEnabled: true, MessagesEnabled: false, PublicationEnabled: true})
		put(h, "operations", false, 200, meli.StoreOperationSettings{OperationsEnabled: false, MessagesEnabled: false, PublicationEnabled: true})
		put(h, "operations", false, 200, meli.StoreOperationSettings{OperationsEnabled: false, MessagesEnabled: false, PublicationEnabled: true})
		other := HandlerWithCollections(&collections.Store{}, stubVerifier{id: "9f25a96b-321b-411b-bc4a-99fa9c65bf42"}, svc)
		put(other, "messages", true, 404, meli.StoreOperationSettings{})
		put(h, "operations", true, 200, meli.StoreOperationSettings{OperationsEnabled: true, MessagesEnabled: false, PublicationEnabled: true})
		put(h, "read_only", true, 200, meli.StoreOperationSettings{OperationsEnabled: true, ReadOnlyProtection: true, PublicationEnabled: true})
		put(h, "publication", false, 200, meli.StoreOperationSettings{OperationsEnabled: true, ReadOnlyProtection: true, PublicationEnabled: false})
		put(other, "read_only", false, 404, meli.StoreOperationSettings{})
		put(h, "read_only", true, 200, meli.StoreOperationSettings{OperationsEnabled: true, ReadOnlyProtection: true, PublicationEnabled: false})
		stores, err := svc.List(ctx, owner)
		if err != nil || len(stores) != 1 || !stores[0].OperationsEnabled || stores[0].MessagesEnabled || !stores[0].ReadOnlyProtection || stores[0].PublicationEnabled || stores[0].Status != "disconnected" {
			t.Fatalf("list did not read back preferences: %+v %v", stores, err)
		}
	})

}
