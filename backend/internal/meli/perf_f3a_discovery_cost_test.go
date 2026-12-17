package meli

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
)

// A bounded discovery enumeration task, exercising real authorization,
// request pacing and page parsing against the existing PG/loopback fixture.
// This does not include the scheduler, inbox write, worker details, retries,
// shared coordinator, or real platform latency.
func TestPERFF3ADiscoveryPaginationCost(t *testing.T) {
	from := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/orders/search" ||
			q.Get("seller.id") != "987654" || q.Get("site") != "MLB" ||
			q.Get("limit") != "3" || q.Get("date_created.from") != from.Format(time.RFC3339) ||
			q.Get("date_created.to") != to.Format(time.RFC3339) {
			t.Errorf("unexpected discovery request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch q.Get("offset") {
		case "0":
			fmt.Fprint(w, `{"results":[{"id":700,"orders":[{"id":10001,"seller":{"id":987654}}]},{"id":701,"orders":[{"id":10002,"seller":{"id":987654}}]},{"id":702,"orders":[{"id":10003,"seller":{"id":987654}}]}],"paging":{"total":4}}`)
		case "3":
			fmt.Fprint(w, `{"results":[{"id":703,"orders":[{"id":10004,"seller":{"id":987654}}]}],"paging":{"total":4}}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	scope := notifications.DiscoveryScope{StoreID: c.store, OwnerID: c.owner, ParentID: c.parent,
		ChildID: "987654", Site: "MLB", Logistic: "remote"}
	const samples = 5
	elapsed := make([]time.Duration, samples)
	for i := 0; i < samples; i++ {
		before := len(c.calls())
		start := time.Now()
		var ids []string
		offset := 0
		for pageNo := 0; pageNo < 2; pageNo++ {
			page, err := c.service.SearchDiscoveryOrders(t.Context(), scope, from, to, offset)
			if err != nil {
				t.Fatal(err)
			}
			if page.Total != 4 || page.Count != 3-pageNo*2 {
				t.Fatalf("unexpected page %+v", page)
			}
			ids = append(ids, page.IDs...)
			offset += page.Count
		}
		elapsed[i] = time.Since(start)
		if offset != 4 || !slices.Equal(ids, []string{"10001", "10002", "10003", "10004"}) || len(c.calls())-before != 2 {
			t.Fatalf("discovery enumeration ids=%v physical_calls=%d", ids, len(c.calls())-before)
		}
	}
	before := len(c.calls())
	scope.ChildID = "999999"
	if _, err := c.service.SearchDiscoveryOrders(t.Context(), scope, from, to, 0); !errors.Is(err, notifications.ErrScope) {
		t.Fatalf("invalid scope classification: %v", err)
	}
	if len(c.calls()) != before || before != 2*samples {
		t.Fatal("invalid scope reached provider or count drifted")
	}
	slices.Sort(elapsed)
	t.Logf("PERF-F3A discovery_enumeration samples=%d physical_gets=%d gets_per_task=2 task_p50=%s task_p95=%s invalid_scope_gets=0 nearest_rank=true",
		samples, before, elapsed[2], elapsed[4])
}
