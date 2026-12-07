package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

func TestMediaSignedReadRouteGuards(t *testing.T) {
	h := HandlerWithMediaAssets(&collections.Store{}, stubVerifier{id: "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"}, nil, nil, nil, nil, nil, nil)
	const path = "/api/v1/products/media-assets/33333333-3333-3333-3333-333333333333/signed-read"
	for _, tc := range []struct {
		method string
		bearer bool
		origin string
		want   int
	}{
		{http.MethodPost, false, "", http.StatusUnauthorized},
		{http.MethodGet, true, "", http.StatusMethodNotAllowed},
		{http.MethodPost, true, "", http.StatusServiceUnavailable},
		{http.MethodPost, true, "https://untrusted.invalid", http.StatusForbidden},
		{http.MethodOptions, false, "https://tauri.localhost", http.StatusNoContent},
	} {
		req := httptest.NewRequest(tc.method, path, nil)
		if tc.bearer {
			req.Header.Set("Authorization", "Bearer test-only")
		}
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("%s returned %d, want %d", tc.method, w.Code, tc.want)
		}
		if tc.origin == "" && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("missing no-store response")
		}
	}
}
