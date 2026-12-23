package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHealth(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	w := httptest.NewRecorder()
	Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d", w.Code)
	}
	var v struct{ Status, Service string }
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Status != "ok" || v.Service != "una-seller-api" {
		t.Fatalf("unexpected health: %+v", v)
	}
}

func TestMethodAndCORS(t *testing.T) {
	for _, tc := range []struct{ origin, want string }{
		{"http://127.0.0.1:1420", "http://127.0.0.1:1420"},
		{"tauri://localhost", "tauri://localhost"},
		{"https://evil.example", ""},
	} {
		r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		Handler().ServeHTTP(w, r)
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != tc.want {
			t.Errorf("origin %q: got %q, want %q", tc.origin, got, tc.want)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	w := httptest.NewRecorder()
	Handler().ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status: %d", w.Code)
	}
}

func TestReadinessDependencyAndShutdown(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	calls := 0
	ping := func(context.Context) error { calls++; return nil }
	handler := readinessHandler(ping, ctx)
	request := func(h http.Handler, method string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/readyz", nil))
		return w
	}
	if w := request(handler, http.MethodGet); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ready"`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("ready response: %d %s", w.Code, w.Body.String())
	}
	if w := request(readinessHandler(nil, ctx), http.MethodGet); w.Code != 503 {
		t.Fatalf("unconfigured readiness: %d", w.Code)
	}
	if w := request(readinessHandler(func(context.Context) error { return errors.New("synthetic private DSN") }, ctx), http.MethodGet); w.Code != 503 || strings.Contains(w.Body.String(), "DSN") {
		t.Fatalf("unavailable readiness: %d %s", w.Code, w.Body.String())
	}
	if w := request(readinessHandler(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, ctx), http.MethodGet); w.Code != 503 {
		t.Fatalf("deadline readiness: %d", w.Code)
	}
	stop()
	if w := request(handler, http.MethodGet); w.Code != 503 || calls != 1 {
		t.Fatalf("closing readiness: %d calls=%d", w.Code, calls)
	}
	if w := request(handler, http.MethodPost); w.Code != 405 {
		t.Fatalf("ready method: %d", w.Code)
	}
}

func TestReadinessRouteCORSAndLiveness(t *testing.T) {
	h := HandlerWithCollections(nil, nil)
	for _, tc := range []struct {
		path, origin, method string
		status               int
	}{
		{"/healthz", "", "GET", 200},
		{"/readyz", "tauri://localhost", "GET", 503},
		{"/readyz", "tauri://localhost", "OPTIONS", 204},
		{"/readyz", "https://evil.example", "GET", 403},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || (tc.origin == "tauri://localhost" && w.Header().Get("Access-Control-Allow-Origin") != tc.origin) ||
			(tc.path == "/readyz" && w.Header().Get("Cache-Control") != "no-store") ||
			(tc.path == "/readyz" && tc.origin == "tauri://localhost" && w.Header().Get("Access-Control-Allow-Methods") != "GET, OPTIONS") {
			t.Fatalf("%s %s status=%d", tc.method, tc.path, w.Code)
		}
	}
}

func TestReadinessPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal("test pool configuration rejected")
	}
	defer pool.Close()
	h := HandlerWithCollections(&collections.Store{DB: pool}, nil)
	request := func() int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		return w.Code
	}
	if got := request(); got != 200 {
		t.Fatalf("configured PG readiness: %d", got)
	}
	pool.Close()
	if got := request(); got != 503 {
		t.Fatalf("closed PG readiness: %d", got)
	}
}
