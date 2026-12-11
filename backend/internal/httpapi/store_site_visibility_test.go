package httpapi

import (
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
		{"PUT", "", `{"store_id":"x","site_id":"MLB","visible":false,"owner_user_id":"x"}`, true, 400},
		{"PUT", "", `{"store_id":"x","site_id":"MLB","visible":false}{}`, true, 400},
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
