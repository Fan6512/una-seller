package httpapi

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestFinanceReportFiltersAndMethod(t *testing.T) {
	now := time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		query string
		ok    bool
	}{
		{"from_day=2026-12-27&to_day=2026-12-27", true},
		{"store_id=11345566-1111-4444-aaaa-111111111111&site=MLB&from_day=2026-09-29&to_day=2026-12-27", true},
		{"from_day=2026-09-28&to_day=2026-12-27", false}, {"from_day=2026-12-28&to_day=2026-12-28", false},
		{"from_day=2026-12-27&to_day=2026-12-27&owner=other", false},
		{"from_day=2026-12-27&from_day=2026-12-26&to_day=2026-12-27", false},
		{"from_day=2026-12-27&to_day=2026-12-27&site=CBT", false},
		{"from_day=2026-12-27&to_day=2026-12-27&store_id=not-a-uuid", false},
		{"from_day=2026-12-27", false},
	} {
		q, err := url.ParseQuery(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, _, ok := financeReportFilters(q, now); ok != tc.ok {
			t.Fatalf("filter %s", tc.query)
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/stores/finance-report", nil)
	storeAPI{}.financeReport(w, r)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("write method accepted: %d", w.Code)
	}
}

func TestFinanceReportRouteOwnerAndOrigin(t *testing.T) {
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"}, &meli.Service{})
	const path = "/api/v1/stores/finance-report"
	for _, tc := range []struct {
		method, origin, token, query string
		status                       int
	}{
		{http.MethodGet, "tauri://localhost", "", "", http.StatusUnauthorized},
		{http.MethodGet, "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "fixture", "", http.StatusForbidden},
		{http.MethodPost, "tauri://localhost", "fixture", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "tauri://localhost", "fixture", "?owner=foreign", http.StatusBadRequest},
		{http.MethodGet, "tauri://localhost", "fixture", "?from_day=%ZZ", http.StatusBadRequest},
	} {
		r := httptest.NewRequest(tc.method, path+tc.query, nil)
		r.Header.Set("Origin", tc.origin)
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if authFastReadRoute(r) {
			t.Fatal("finance report must retain full verification")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("route %s %s returned %d, want %d", tc.method, tc.origin, w.Code, tc.status)
		}
	}
}
