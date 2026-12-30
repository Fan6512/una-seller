package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestPublicationExactBatchReceiptHTTP(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("disposable PG17 required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cs, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.DB.Close()
	if err = migrations.Apply(ctx, cs.DB); err != nil {
		t.Fatal(err)
	}
	var owner, other, batch string
	if err = cs.DB.QueryRow(ctx, `SELECT gen_random_uuid()::text,gen_random_uuid()::text,gen_random_uuid()::text`).Scan(&owner, &other, &batch); err != nil {
		t.Fatal(err)
	}
	if _, err = cs.DB.Exec(ctx, `INSERT INTO app.users(id) VALUES($1),($2)`, owner, other); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, q := range []string{
			`DELETE FROM app.cbt_publication_batch_seals WHERE owner_user_id IN ($1,$2)`,
			`DELETE FROM app.users WHERE id IN ($1,$2)`,
		} {
			if _, err := cs.DB.Exec(context.Background(), q, owner, other); err != nil {
				t.Error(err)
			}
		}
	}()
	svc, err := meli.NewService(cs.DB, meli.Config{ClientID: "fixture", ClientSecret: "fixture", RedirectURI: "https://example.invalid" + meli.CallbackPath, TokenEncryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	handler := HandlerWithCollections(cs, stubVerifier{id: owner}, svc)
	path := "/api/v1/products/publication-batches/receipt?batch_id=" + batch
	call := func(handler http.Handler, method, url, body, origin, auth, contentType string, want int, status string) {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d / %d %s", method, url, w.Code, want, w.Body.String())
		}
		if status != "" {
			var receipt meli.PublicationBatchReceipt
			if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || receipt.ID != batch || receipt.Status != status ||
				receipt.Admitted == nil || receipt.Jobs == nil || len(receipt.Jobs) != 0 || len(receipt.Admitted) != 0 || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("bad exact receipt: %+v %v", receipt, err)
			}
		}
	}
	const auth = "Bearer synthetic"
	const jsonType = "application/json"
	call(handler, "GET", path, "", "", "", "", 401, "")
	call(handler, "POST", path, "{}", "https://example.invalid", auth, jsonType, 403, "")
	call(handler, "POST", path, "{}", "", auth, "text/plain", 415, "")
	call(handler, "POST", path, `{"owner":"foreign"}`, "", auth, jsonType, 400, "")
	call(handler, "POST", path, "null", "", auth, jsonType, 400, "")
	call(handler, "DELETE", path, "", "", auth, "", 405, "")
	call(handler, "GET", "/api/v1/products/publication-batches/receipt?batch_id=not-a-uuid", "", "", auth, "", 400, "")
	call(handler, "GET", path, "", "", auth, "", 200, "not_registered")
	call(handler, "POST", path, "{}", "", auth, jsonType, 200, "sealed")
	call(handler, "GET", path, "", "", auth, "", 200, "sealed")
	call(handler, "POST", path, "{}", "", auth, jsonType, 200, "sealed")
	call(HandlerWithCollections(cs, stubVerifier{id: other}, svc), "GET", path, "", "", auth, "", 200, "not_registered")
}
