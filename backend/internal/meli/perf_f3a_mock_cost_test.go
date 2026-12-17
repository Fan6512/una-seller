package meli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync/atomic"
	"testing"
	"time"
)

// F3A measures actual HTTP attempts at existing read wrappers against a
// loopback fixture. These are wrapper scenarios, not complete business tasks,
// shared-PG coordinator timings, or real platform quota measurements.
func TestPERFF3AMockReadCosts(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected HTTP method: %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/marketplace/orders/429" {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	s := Service{apiURL: server.URL, client: server.Client()}
	const samples = 5
	type sampleCase struct {
		name string
		want int64
		run  func() error
	}
	cases := []sampleCase{
		{"order_two_reads", 2, func() error {
			var raw json.RawMessage
			for _, path := range []string{"/marketplace/orders/101", "/marketplace/shipments/201/costs"} {
				if _, err := s.orderGET(t.Context(), "fixture", path, &raw); err != nil {
					return err
				}
			}
			return nil
		}},
		{"import_two_reads", 2, func() error {
			get := s.importSourceGetterWithRetry(t.Context(), "fixture", nil)
			var raw json.RawMessage
			for _, path := range []string{"/marketplace/items/MLB1", "/marketplace/items/MLB2"} {
				if err := get(path, &raw); err != nil {
					return err
				}
			}
			return nil
		}},
		{"listing_direct_read", 1, func() error {
			var raw json.RawMessage
			_, err := s.listingGET(t.Context(), "fixture", "/categories/MLB1", &raw, nil)
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			elapsed := make([]time.Duration, 0, samples)
			var count int64
			for i := 0; i < samples; i++ {
				before := calls.Load()
				start := time.Now()
				if err := c.run(); err != nil {
					t.Fatal(err)
				}
				elapsed = append(elapsed, time.Since(start))
				actual := calls.Load() - before
				if actual != c.want {
					t.Fatalf("physical GETs=%d want=%d", actual, c.want)
				}
				count += actual
			}
			sort.Slice(elapsed, func(i, j int) bool { return elapsed[i] < elapsed[j] })
			t.Logf("PERF-F3A mock_wrapper=%s samples=%d physical_gets=%d gets_per_sample=%d elapsed_p50=%s elapsed_p95=%s nearest_rank=true", c.name, samples, count, c.want, elapsed[2], elapsed[4])
		})
	}
	t.Run("local_busy_and_upstream_cooldown", func(t *testing.T) {
		var raw json.RawMessage
		before := calls.Load()
		s.orderRequests.Lock()
		status, err := s.orderGET(t.Context(), "fixture", "/marketplace/orders/101", &raw)
		s.orderRequests.Unlock()
		if status != http.StatusConflict || !errors.Is(err, ErrOrderBusy) || calls.Load() != before {
			t.Fatalf("local busy sent HTTP or returned wrong status: %d %v", status, err)
		}
		status, err = s.orderGET(t.Context(), "fixture", "/marketplace/orders/429", &raw)
		if status != http.StatusTooManyRequests || err == nil || calls.Load() != before+1 {
			t.Fatalf("429 physical request mismatch: %d %v", status, err)
		}
		status, err = s.orderGET(t.Context(), "fixture", "/marketplace/orders/101", &raw)
		if status != http.StatusTooManyRequests || err == nil || calls.Load() != before+1 {
			t.Fatalf("cooldown must suppress additional HTTP: %d %v", status, err)
		}
		t.Log("PERF-F3A local_busy_gets=0 upstream_429_gets=1 cooldown_gets=0 PASS")
	})
}
