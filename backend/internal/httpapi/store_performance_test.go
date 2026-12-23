package httpapi

import (
	"net/http/httptest"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestStorePerformanceHTTP(t *testing.T) {
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: "9f25a96b-321b-411b-bc4a-99fa9c65bf42"}, &meli.Service{})
	for _, tc := range []struct {
		method string
		auth   bool
		want   int
	}{
		{"GET", false, 401}, {"POST", true, 405}, {"GET", true, 404},
	} {
		r := httptest.NewRequest(tc.method, "/api/v1/stores/not-a-uuid/performance", nil)
		if tc.auth {
			r.Header.Set("Authorization", "Bearer fixture")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s %v got %d want %d", tc.method, tc.auth, w.Code, tc.want)
		}
	}
}
