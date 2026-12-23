package httpapi

import (
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStoreOperationSettingsHTTP(t *testing.T) {
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: "9f25a96b-321b-411b-bc4a-99fa9c65bf42"}, &meli.Service{})
	for _, tc := range []struct {
		method, body string
		auth         bool
		want         int
	}{
		{"PUT", "{}", false, 401}, {"POST", "{}", true, 405}, {"PUT", `{"store_id":"9f25a96b-321b-411b-bc4a-99fa9c65bf42","setting":"operations"}`, true, 400},
		{"PUT", `{"store_id":"x","setting":"messages","enabled":false}`, true, 400}, {"PUT", `{"store_id":"9f25a96b-321b-411b-bc4a-99fa9c65bf42","setting":"all","enabled":false}`, true, 400},
		{"PUT", `{"store_id":"9f25a96b-321b-411b-bc4a-99fa9c65bf42","setting":"messages","enabled":false,"owner_user_id":"x"}`, true, 400},
		{"PUT", `{"store_id":"9f25a96b-321b-411b-bc4a-99fa9c65bf42","setting":"messages","enabled":false}{}`, true, 400},
	} {
		r := httptest.NewRequest(tc.method, "/api/v1/account/store-operation-settings", strings.NewReader(tc.body))
		if tc.auth {
			r.Header.Set("Authorization", "Bearer fixture")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s %s got %d want %d", tc.method, tc.body, w.Code, tc.want)
		}
	}
	r := httptest.NewRequest(http.MethodOptions, "/api/v1/account/store-operation-settings", nil)
	r.Header.Set("Origin", "http://tauri.localhost")
	r.Header.Set("Access-Control-Request-Method", "PUT")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 || !strings.Contains(w.Header().Get("Access-Control-Allow-Methods"), "PUT") {
		t.Fatalf("preflight: %d", w.Code)
	}
}
