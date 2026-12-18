package meli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Two service instances with independent pools use the real shared PG
// coordinator. A foreground GET fences a background read at another
// instance; a durable 429 then suppresses further physical requests.
func TestPERFF3AFifthCoordinatorContention(t *testing.T) {
	s, db, _, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s.cfg.ClientID = store
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), "DELETE FROM app.meli_order_read_coordination WHERE application_id=$1", store); err != nil {
			t.Error(err)
		}
	})
	otherDB, err := pgxpool.NewWithConfig(ctx, db.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer otherDB.Close()
	other, err := NewService(otherDB, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, service := range []*Service{s, other} {
		if err := service.EnableSharedOrderCoordination(ctx); err != nil {
			t.Fatal(err)
		}
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet {
			t.Error("unexpected method")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/marketplace/orders/123":
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			w.Write([]byte("{}"))
		case "/marketplace/orders/429":
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			t.Error("unexpected physical GET")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	s.apiURL, other.apiURL = server.URL, server.URL
	result := make(chan error, 1)
	go func() {
		var raw json.RawMessage
		_, err := s.orderGET(ctx, "fixture", "/marketplace/orders/123", &raw)
		result <- err
	}()
	defer func() {
		cancel()
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	start := time.Now()
	var raw json.RawMessage
	status, err := other.orderGET(backgroundOrderRead(ctx), "fixture", "/marketplace/orders/456", &raw)
	busyElapsed := time.Since(start)
	if status != http.StatusConflict || !errors.Is(err, ErrOrderBusy) || calls.Load() != 1 {
		t.Fatalf("contended read status=%d err=%v calls=%d", status, err, calls.Load())
	}
	close(release)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	status, err = other.orderGET(ctx, "fixture", "/marketplace/orders/429", &raw)
	var limited *OrderRateLimitError
	if status != 429 || !errors.As(err, &limited) || calls.Load() != 2 {
		t.Fatalf("429 status=%d err=%v calls=%d", status, err, calls.Load())
	}
	status, err = s.orderGET(ctx, "fixture", "/marketplace/orders/456", &raw)
	if status != 429 || !errors.As(err, &limited) || calls.Load() != 2 {
		t.Fatalf("cooldown status=%d err=%v calls=%d", status, err, calls.Load())
	}
	t.Logf("PERF-F3A fifth shared_contention PASS physical_gets=2 busy_gets=0 cooldown_gets=0 busy_elapsed=%s independent_pools=true", busyElapsed)
}
