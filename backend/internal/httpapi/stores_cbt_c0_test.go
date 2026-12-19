package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestCBTC0ProbeRequiresPostAndSession(t *testing.T) {
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{})
	const path = "/api/v1/stores/6cbe41df-69cb-4594-9bad-a5473aa1a5fb/publication-mode/probe"
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, path, nil))
	if get.Code != http.StatusMethodNotAllowed || get.Header().Get("Allow") != "POST" {
		t.Fatalf("GET status=%d allow=%q", get.Code, get.Header().Get("Allow"))
	}
	post := httptest.NewRecorder()
	h.ServeHTTP(post, httptest.NewRequest(http.MethodPost, path, nil))
	if post.Code != http.StatusUnauthorized || post.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("unauthenticated POST status=%d challenge=%q", post.Code, post.Header().Get("WWW-Authenticate"))
	}
}

func TestAfterSalesReadEndpointRequiresGetAndSession(t *testing.T) {
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{})
	const path = "/api/v1/stores/after-sales"
	post := httptest.NewRecorder()
	h.ServeHTTP(post, httptest.NewRequest(http.MethodPost, path, nil))
	if post.Code != http.StatusMethodNotAllowed || post.Header().Get("Allow") != "GET" {
		t.Fatalf("POST status=%d allow=%q", post.Code, post.Header().Get("Allow"))
	}
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, path, nil))
	if get.Code != http.StatusUnauthorized || get.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("unauthenticated GET status=%d challenge=%q", get.Code, get.Header().Get("WWW-Authenticate"))
	}
}

func TestStoreDisplayNameRejectsMalformedJSONBeforeStoreLookup(t *testing.T) {
	const owner = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	const path = "/api/v1/stores/6cbe41df-69cb-4594-9bad-a5473aa1a5fb/display-name"
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: owner}, &meli.Service{})
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "unknown field", body: `{"display_name":"x","extra":1}`},
		{name: "trailing JSON", body: `{"display_name":"x"}{}`},
		{name: "missing display_name", body: `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer synthetic-session")
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s, want 400", w.Code, w.Body.String())
			}
		})
	}
}

func TestStoreDisplayNameRequiresPatchAndSession(t *testing.T) {
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{})
	const path = "/api/v1/stores/6cbe41df-69cb-4594-9bad-a5473aa1a5fb/display-name"
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, path, nil))
	if get.Code != http.StatusMethodNotAllowed || get.Header().Get("Allow") != "PATCH" {
		t.Fatalf("GET status=%d allow=%q", get.Code, get.Header().Get("Allow"))
	}
	patch := httptest.NewRecorder()
	h.ServeHTTP(patch, httptest.NewRequest(http.MethodPatch, path, strings.NewReader(`{"display_name":"主店铺"}`)))
	if patch.Code != http.StatusUnauthorized || patch.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("unauthenticated PATCH status=%d challenge=%q", patch.Code, patch.Header().Get("WWW-Authenticate"))
	}
}

func TestAfterSalesConversationRejectsIncompleteScope(t *testing.T) {
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"}, &meli.Service{})
	for _, q := range []string{
		"kind=message&pack_id=700",
		"kind=message&seller_id=111",
		"kind=message&pack_id=700&seller_id=111&site_id=MLB",
		"kind=claim&pack_id=700&seller_id=111",
		"kind=message&pack_id=700&pack_id=701&seller_id=111",
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/stores/after-sales?"+q, nil)
		req.Header.Set("Authorization", "Bearer fixture")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("incomplete conversation scope %q: status=%d cache=%q", q, w.Code, w.Header().Get("Cache-Control"))
		}
	}
}

func TestAfterSalesRefreshMethodAuthenticationAndDefaultGate(t *testing.T) {
	const path = "/api/v1/stores/after-sales/refresh"
	const owner = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	const body = `{"store_id":"6cbe41df-69cb-4594-9bad-a5473aa1a5fb","site_id":"MLB","seller_id":"987654","pack_id":"700"}`
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: owner}, &meli.Service{})
	for _, tc := range []struct {
		method, body, bearer string
		want                 int
	}{
		{http.MethodGet, "", "", http.StatusMethodNotAllowed},
		{http.MethodPost, body, "", http.StatusUnauthorized},
		{http.MethodPost, body + "{}", "fixture", http.StatusBadRequest},
		{http.MethodPost, `{"owner":"other"}`, "fixture", http.StatusBadRequest},
		{http.MethodPost, body, "fixture", http.StatusServiceUnavailable},
	} {
		r := httptest.NewRequest(tc.method, path, strings.NewReader(tc.body))
		if tc.bearer != "" {
			r.Header.Set("Authorization", "Bearer "+tc.bearer)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("method %s status=%d expected=%d cache=%s", tc.method, w.Code, tc.want, w.Header().Get("Cache-Control"))
		}
	}
}

func TestAfterSalesReplyDefaultGate(t *testing.T) {
	const owner = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	const body = `{"kind":"question","store_id":"6cbe41df-69cb-4594-9bad-a5473aa1a5fb","site_id":"MLB","seller_id":"987654","resource_id":"123","text":"reply","confirmed":true,"checked_at":"2026-12-12T00:00:00Z"}`
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: owner}, &meli.Service{})
	for _, tc := range []struct {
		method, body string
		auth         bool
		want         int
	}{
		{"GET", "", false, 405}, {"POST", body, false, 401}, {"POST", body + "{}", true, 400}, {"POST", body, true, 503},
	} {
		r := httptest.NewRequest(tc.method, "/api/v1/stores/after-sales/reply", strings.NewReader(tc.body))
		if tc.auth {
			r.Header.Set("Authorization", "Bearer fixture")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestOperatingModeEnsureRequiresPostAndSession(t *testing.T) {
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{})
	const path = "/api/v1/stores/6cbe41df-69cb-4594-9bad-a5473aa1a5fb/operating-mode/ensure"
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, path, nil))
	if get.Code != http.StatusMethodNotAllowed || get.Header().Get("Allow") != "POST" {
		t.Fatalf("GET status=%d allow=%q", get.Code, get.Header().Get("Allow"))
	}
	post := httptest.NewRecorder()
	h.ServeHTTP(post, httptest.NewRequest(http.MethodPost, path, nil))
	if post.Code != http.StatusUnauthorized || post.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("unauthenticated POST status=%d challenge=%q", post.Code, post.Header().Get("WWW-Authenticate"))
	}
}
