package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/media"
)

func TestCopyImageRouteGuards(t *testing.T) {
	const owner = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	const path = "/api/v1/products/not-a-uuid/copy-images"
	a := collectionAPI{store: &collections.Store{}, verifier: stubVerifier{id: owner}}
	gate := &copyRouteStub{enabled: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/products/{id}/copy-images", a.copyImageRoute(gate, nil, false))
	mux.HandleFunc("/api/v1/products/{id}/copy-images/upload", a.copyImageRoute(gate, nil, true))
	for _, tc := range []struct {
		method, path, body, origin string
		bearer, enabled            bool
		want                       int
	}{
		{"GET", path, "", "", false, true, 401},
		{"GET", path, "", "", true, false, 503},
		{"GET", path, "", "https://untrusted.invalid", true, true, 403},
		{"POST", path, "", "", true, true, 405},
		{"PUT", path, `{"owner":"other"}`, "", true, true, 400},
		{"PUT", path, `{"expected_revision":1,"action":"confirm_review"}{}`, "", true, true, 400},
		{"GET", path, "", "", true, true, 404},
		{"PUT", path, `{"expected_revision":1,"action":"confirm_review"}`, "", true, true, 404},
		{"POST", path + "/upload", "", "", true, true, 503},
	} {
		gate.enabled = tc.enabled
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.bearer {
			req.Header.Set("Authorization", "Bearer test-only")
		}
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: %d %s, want %d", tc.method, tc.path, w.Code, w.Body, tc.want)
		}
	}
	if authFastReadRoute(httptest.NewRequest("GET", "/api/v1/products/"+owner+"/copy-images", nil)) {
		t.Fatal("managed image state must use full owner verification")
	}
	h := HandlerWithMediaAssets(&collections.Store{}, stubVerifier{id: owner}, nil, nil, nil, nil, nil, nil)
	for _, suffix := range []string{"", "/upload"} {
		req := httptest.NewRequest("OPTIONS", path+suffix, nil)
		req.Header.Set("Origin", "https://tauri.localhost")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusNoContent {
			t.Fatalf("registered image route CORS: %d", w.Code)
		}
		req = httptest.NewRequest("GET", path+suffix, nil)
		req.Header.Set("Authorization", "Bearer test-only")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("registered disabled image route: %d", w.Code)
		}
	}
}

func TestManagedImageRouteGuards(t *testing.T) {
	const owner = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	const base = "/api/v1/products/"
	const thumb = base + "media-assets/" + owner + "/thumbnail"
	const usage = base + "media-assets/usage"
	const attach = base + owner + "/images/import"
	for _, tc := range []struct {
		method, path, body, origin string
		bearer, enabled            bool
		want                       int
	}{
		{"GET", usage, "", "", false, true, 401},
		{"GET", usage, "", "", true, false, 503},
		{"POST", usage, "", "", true, true, 405},
		{"POST", thumb + "?size=200", "", "https://untrusted.invalid", true, true, 403},
		{"POST", thumb + "?size=600&size=200", "", "", true, true, 400},
		{"POST", thumb + "?size=800", "", "", true, true, 400},
		{"GET", thumb, "", "", true, true, 405},
		{"POST", attach, `{"expected_revision":1}`, "", true, true, 400},
		{"POST", attach, `{"expected_revision":1,"confirm":true,"urls":[]}`, "", true, true, 400},
		{"POST", attach, "", "", true, false, 503},
		{"POST", attach, "", "", false, true, 401},
	} {
		var service *media.AssetService
		if tc.enabled {
			service = &media.AssetService{}
		}
		handler := HandlerWithMediaAssets(&collections.Store{}, stubVerifier{id: owner}, nil, nil, nil, nil, nil, service)
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.bearer {
			req.Header.Set("Authorization", "Bearer test-only")
		}
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.want || (tc.origin == "" && w.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("%s %s: %d %s want %d", tc.method, tc.path, w.Code, w.Body, tc.want)
		}
	}
	if authFastReadRoute(httptest.NewRequest("GET", usage, nil)) {
		t.Fatal("usage requires full owner verification")
	}
}
