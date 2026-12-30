package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/Fan6512/una-seller/backend/migrations"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPublicationHistoryHTTP(t *testing.T) {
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
	svc, err := meli.NewService(cs.DB, meli.Config{PublicationWorkerEnabled: true, ClientID: "test", ClientSecret: "test", RedirectURI: "https://example.invalid" + meli.CallbackPath, TokenEncryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	handler := HandlerWithCollections(cs, stubVerifier{id: "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"}, svc)
	for _, test := range []struct {
		method, body, origin string
		want                 int
	}{
		{"GET", "", "", 200}, {"POST", `{"owner":"other"}`, "", 400}, {"POST", `{}`, "https://example.invalid", 403}, {"POST", `{}`, "", 409}, {"DELETE", "", "", 405},
	} {
		req := httptest.NewRequest(test.method, "/api/v1/products/publication-batches?offset=0", strings.NewReader(test.body))
		req.Header.Set("Authorization", "Bearer test-only")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", test.origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != test.want || test.want == 200 && !strings.Contains(w.Body.String(), `"jobs":[]`) {
			t.Fatal("batch", w.Code, w.Body.String())
		}
	}
	for query, want := range map[string]int{"offset=-1": 400, "offset=1000001": 400, "offset=0": 200} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/products/publication-records?"+query, nil)
		req.Header.Set("Authorization", "Bearer test-only")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(query, w.Code, w.Body.String())
		}
		if want == 200 {
			var body struct {
				Records []meli.PublicationRecord
				More    *bool
			}
			if json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Records == nil || len(body.Records) != 0 || body.More == nil || *body.More {
				t.Fatal(w.Body.String())
			}
		}
	}
}
