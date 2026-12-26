package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestStoreMarketplaceSyncRequiresExplicitOwnerConfirmation(t *testing.T) {
	const id = "9f25a96b-321b-411b-bc4a-99fa9c65bf42"
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: id}, &meli.Service{})
	for _, tc := range []struct {
		method, body string
		auth         bool
		status       int
	}{
		{"GET", "", true, 405},
		{"POST", `{"confirmed":true}`, false, 401},
		{"POST", `{}`, true, 400},
		{"POST", `{"confirmed":false}`, true, 400},
		{"POST", `{"confirmed":true,"owner":"another"}`, true, 400},
		{"POST", `{"confirmed":true}{}`, true, 400},
	} {
		r := httptest.NewRequest(tc.method, "/api/v1/stores/"+id+"/marketplaces/sync", strings.NewReader(tc.body))
		if tc.auth {
			r.Header.Set("Authorization", "Bearer fixture")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("got %d want %d", w.Code, tc.status)
		}
	}
}
