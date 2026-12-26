package httpapi

import (
	"net/http/httptest"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestStoreInformationRoutesRequireOwnerAndMethod(t *testing.T) {
	const owner = "9f25a96b-321b-411b-bc4a-99fa9c65bf42"
	const refresh = "/api/v1/stores/" + owner + "/information/refresh"
	handler := HandlerWithCollections(&collections.Store{}, stubVerifier{id: owner}, &meli.Service{})
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/api/v1/stores/information", 401},
		{"POST", "/api/v1/stores/information", 405},
		{"POST", refresh, 401},
		{"GET", refresh, 405},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: status %d", tc.method, tc.path, w.Code)
		}
	}
}
