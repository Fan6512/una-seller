package httpapi

import (
	"errors"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCopyReceiptReadOnlyRoutes(t *testing.T) {
	const owner = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	const query = "?request_id=req&store_id=store&site_id=MLB&logistic_type=remote&item_id=MLB1"
	a := collectionAPI{store: &collections.Store{}, verifier: stubVerifier{id: owner}}
	for _, tc := range []struct {
		action, method, query string
		auth                  bool
		err                   error
		status                int
	}{
		{"receipt", "GET", query, true, nil, 200}, {"worker", "GET", "?store_id=store", true, nil, 200},
		{"receipt", "POST", query, true, nil, 405}, {"receipt", "GET", query, false, nil, 401},
		{"receipt", "GET", query + "&store_id=other", true, nil, 400}, {"receipt", "GET", query + "&owner=other", true, nil, 400},
		{"receipt", "GET", query, true, meli.ErrCopyTaskNotFound, 404}, {"receipt", "GET", query, true, errors.New("do-not-leak"), 503},
		{"worker", "GET", "?store_id=store", true, meli.ErrCopyTaskNotFound, 404}, {"worker", "POST", "?store_id=store", true, nil, 405},
	} {
		s := &copyRouteStub{enabled: true, err: tc.err}
		req := httptest.NewRequest(tc.method, "/check"+tc.query, nil)
		if tc.auth {
			req.Header.Set("Authorization", "Bearer test-only")
		}
		w := httptest.NewRecorder()
		a.copyTaskRoute(s, tc.action)(w, req)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "do-not-leak") {
			t.Fatalf("%+v => %d %s", tc, w.Code, w.Body.String())
		}
		if w.Code == http.StatusOK && (s.owner != owner || (tc.action == "receipt" && (!strings.Contains(w.Body.String(), "observed") || s.in.RequestID != "req" || s.in.StoreID != "store"))) {
			t.Fatalf("expected authorized observation, not creation: %+v", s)
		}
	}
}
