package meli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestStorePerformanceProjection(t *testing.T) {
	m := Marketplace{UserID: "987654", SiteID: "MLB", LogisticType: "remote"}
	var response reputationResponse
	if err := json.Unmarshal([]byte(`{"user_id":123,"site_id":"CBT","seller_reputation":[{"user_id":987654,"site_id":"MLB","logistic_type":"remote","seller_reputation":{"level_id":"5_green","power_seller_status":"gold","transactions":{"total":0,"completed":0,"period":"historic"},"metrics":{"claims":{"rate":0.0166,"value":4,"period":"60 days"},"cancellations":{"rate":-1},"delayed_handling_time":{"value":-1}}}},{"user_id":999,"site_id":"MLB","logistic_type":"remote","seller_reputation":{"level_id":"1_red"}}]}`), &response); err != nil {
		t.Fatal(err)
	}
	rep := reputationFor(response, m)
	if rep == nil || rep.Level != "5_green" || rep.Transactions.Total == nil || *rep.Transactions.Total != 0 || rep.Transactions.Canceled != nil || rep.Metrics.Claims.Rate == nil || *rep.Metrics.Claims.Rate != 0.0166 || rep.Metrics.Cancellations.Rate != nil || rep.Metrics.Delayed.Value != nil {
		t.Fatalf("bad projection: %+v", rep)
	}
	response.Items = append(response.Items, response.Items[0])
	if reputationFor(response, m) != nil {
		t.Fatal("ambiguous reputation accepted")
	}
	var caps []listingCapacityRow
	if err := json.Unmarshal([]byte(`[{"user_id":987654,"site_id":"MLB","logistic_type":"remote","quota":0,"total_items":3},{"user_id":987654,"site_id":"MLB","logistic_type":"fulfillment","quota":50,"total_items":2}]`), &caps); err != nil {
		t.Fatal(err)
	}
	unlimited := capacityFor(caps, m)
	if unlimited == nil || unlimited.Quota != 0 || unlimited.Used != 3 || unlimited.Remaining != nil {
		t.Fatalf("unexpected unlimited: %+v", unlimited)
	}
	m.LogisticType = "fulfillment"
	limited := capacityFor(caps, m)
	if limited == nil || limited.Remaining == nil || *limited.Remaining != 48 {
		t.Fatalf("unexpected limited: %+v", limited)
	}
	caps = append(caps, caps[1])
	if capacityFor(caps, m) != nil {
		t.Fatal("ambiguous cap accepted")
	}
}

func TestStorePerformancePostgres(t *testing.T) {
	var parent string
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected platform write")
			w.WriteHeader(405)
			return
		}
		switch r.URL.Path {
		case "/global/users/seller_reputation":
			fmt.Fprintf(w, `{"user_id":%s,"site_id":"CBT","seller_reputation":[{"user_id":987654,"site_id":"MLB","logistic_type":"remote","seller_reputation":{"level_id":"5_green","transactions":{"total":5,"period":"historic"},"metrics":{"claims":{"rate":0,"value":0,"period":"60 days"}}}},{"user_id":123,"site_id":"MLM","logistic_type":"remote","seller_reputation":{"level_id":"1_red"}}]}`, parent)
		case "/marketplace/users/cap":
			fmt.Fprint(w, `[{"user_id":987654,"site_id":"MLB","logistic_type":"remote","quota":10,"total_items":2},{"user_id":123,"site_id":"MLM","logistic_type":"remote","quota":100,"total_items":1}]`)
		default:
			t.Error("unexpected upstream endpoint")
			w.WriteHeader(404)
		}
	})
	parent = c.parent
	ctx := t.Context()
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "read_only", true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "publication", false); err != nil {
		t.Fatal(err)
	}
	out, err := c.service.ReadStorePerformance(ctx, c.owner, c.store)
	if err != nil || len(out.Items) != 1 || out.Items[0].Reputation == nil || out.Items[0].Capacity == nil || out.Items[0].Capacity.Remaining == nil || *out.Items[0].Capacity.Remaining != 8 || out.ReputationCheckedAt == nil || out.CapacityCheckedAt == nil || len(c.calls()) != 2 {
		t.Fatalf("safe read failed: %+v %v calls=%d", out, err, len(c.calls()))
	}
	if _, err := c.service.ReadStorePerformance(ctx, "9f25a96b-321b-411b-bc4a-99fa9c65bf42", c.store); !errors.Is(err, ErrStoreNotFound) || len(c.calls()) != 2 {
		t.Fatal("cross-owner call escaped", err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "operations", false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.ReadStorePerformance(ctx, c.owner, c.store); !errors.Is(err, ErrStoreOperationsPaused) || len(c.calls()) != 2 {
		t.Fatal("paused store sent request", err)
	}
}

func TestStorePerformanceUnverifiedSourcePostgres(t *testing.T) {
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/global/users/seller_reputation" {
			fmt.Fprint(w, `{"user_id":0,"site_id":"CBT","seller_reputation":[]}`)
			return
		}
		if r.URL.Path == "/marketplace/users/cap" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		t.Error("unexpected path")
		w.WriteHeader(404)
	})
	out, err := c.service.ReadStorePerformance(t.Context(), c.owner, c.store)
	if err != nil || len(out.Items) != 1 || out.Items[0].Capacity != nil || out.Items[0].Reputation != nil || out.ReputationCheckedAt != nil || out.CapacityCheckedAt != nil {
		t.Fatalf("unverified source rendered as known: %+v %v", out, err)
	}
}

func TestStorePerformanceProtection(t *testing.T) {
	empty, blank, invalid, level, date := "", " ", "unknown", "4_light_green", "2026-12-31T00:00:00Z"
	for _, tc := range []struct {
		name, excluded string
		level, date    *string
		want           bool
	}{
		{"absent", "", nil, nil, false},
		{"whitespace", " \t\n", nil, nil, false},
		{"null", " null ", nil, nil, false},
		{"empty_array", " [ ] ", nil, nil, false},
		{"empty_object", " { } ", nil, nil, false},
		{"empty_string", "\"\"", nil, nil, false},
		{"blank_nested", `{"metrics":[{},null," "]}`, nil, nil, false},
		{"invalid_explicit", "null", &invalid, &blank, false},
		{"empty_explicit", "{}", &empty, &empty, false},
		{"level", "null", &level, nil, true},
		{"date", "[]", nil, &date, true},
		{"excluded_data", `{"metrics":{"claims":{"rate":0}}}`, nil, nil, true},
		{"excluded_scalar", "0", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasReputationProtection(tc.level, tc.date, json.RawMessage(tc.excluded)); got != tc.want {
				t.Fatalf("protected=%v want %v", got, tc.want)
			}
		})
	}
}
