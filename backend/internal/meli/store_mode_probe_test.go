package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestIndependentStoreModeProbeBoundaries(t *testing.T) {
	const self = `{"id":7000,"site_id":"CBT","status":{"sell":{"allow":true}}}`
	const mapping = `{"user_id":7000,"site_id":"CBT","marketplaces":[{"user_id":8000,"site_id":"MLM","logistic_type":"remote","business_model":"CBT CN International Drop Shipping","user_product":true}]}`
	for _, tc := range []struct {
		name, me, markets string
		status            int
		fence             error
		wantCategory      string
		wantCalls         int
	}{
		{"success", self, mapping, 200, nil, "", 2},
		{"wrong_parent", strings.Replace(self, "7000", "9000", 1), mapping, 200, nil, "identity_mismatch", 1},
		{"wrong_child", self, strings.Replace(mapping, "8000", "9000", 1), 200, nil, "identity_mismatch", 2},
		{"missing_mapping", self, `{"user_id":7000,"site_id":"CBT"}`, 200, nil, "identity_mismatch", 2},
		{"wrong_site", self, strings.Replace(mapping, "MLM", "MLB", 1), 200, nil, "identity_mismatch", 2},
		{"throttled", self, mapping, 429, nil, "http_rejected", 2},
		{"masked_response", self, `{"user_id":7000,"site_id":"CBT","marketplaces":[{"user_id":8000,"site_id":"MLM","logistic_type":"remote"}]}`, 200, nil, "", 2},
		{"paused_after_self", self, mapping, 200, ErrStoreOperationsPaused, "store_paused", 1},
		{"revoked_after_self", self, mapping, 200, ErrCBTProbeStale, "authorization_changed", 1},
		{"deadline_after_self", self, mapping, 200, context.DeadlineExceeded, "deadline", 1},
		{"cancelled_after_self", self, mapping, 200, context.Canceled, "cancelled", 1},
		{"bad_shape", self, `private response text`, 200, nil, "invalid_response_shape", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			paths := []string{}
			readPaths := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), paths...) }
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fake-access-token" {
					t.Error("unexpected provider method or credential")
				}
				switch r.URL.Path {
				case "/users/me":
					fmt.Fprint(w, tc.me)
				case "/users/7000":
					http.Error(w, "secret seller tag response", http.StatusForbidden)
				case "/marketplace/users/7000":
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.markets)
				default:
					t.Error("unexpected provider request")
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			service := &Service{client: server.Client(), apiURL: server.URL}
			auth := AuthorizedStore{SellerID: "7000", AccessToken: "fake-access-token", Verified: true, Markets: []Marketplace{{UserID: json.Number("8000"), SiteID: "MLM", LogisticType: "remote"}}}
			checks := 0
			result, err := service.collectStoreModeEvidence(t.Context(), auth, func() error {
				checks++
				if checks == 2 {
					return tc.fence
				}
				return nil
			})
			expected := []string{"/users/me", "/marketplace/users/7000"}[:tc.wantCalls]
			if !reflect.DeepEqual(readPaths(), expected) {
				t.Fatalf("unexpected read sequence: %v", readPaths())
			}
			if tc.wantCategory != "" {
				if err == nil || cbtReadCategory(err) != tc.wantCategory || len(result.Sites) != 0 {
					t.Fatalf("failed observation not fenced: category=%s", cbtReadCategory(err))
				}
				if strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "fake-access-token") {
					t.Fatal("unsafe provider detail")
				}
				if tc.status == 429 {
					var failure cbtReadFailure
					if !errors.As(err, &failure) || failure.status != 429 {
						t.Fatal("429 classification lost")
					}
				}
				return
			}
			if err != nil || result.Mode != publicationUnverified || result.EvidenceLevel != "" || result.UserProductSeller != "" || result.WarehouseManagement != "" || len(result.Sites) != 1 || result.CheckedAt.IsZero() {
				t.Fatal("display observation became publication evidence or failed")
			}
			site := result.Sites[0]
			if tc.name == "masked_response" {
				if site.OfficialBusinessModel != "unverified" || site.UserProduct != "unverified" {
					t.Fatal("missing field guessed")
				}
				return
			}
			if site.OfficialBusinessModel != "CBT CN International Drop Shipping" || site.UserProduct != "enabled" {
				t.Fatal("documented flags not retained")
			}
			mu.Lock()
			paths = nil
			mu.Unlock()
			full, err := service.collectPublicationEvidence(context.Background(), auth)
			if err == nil || full.Mode != "" || len(full.Sites) != 0 || !reflect.DeepEqual(readPaths(), []string{"/users/me", "/users/7000"}) {
				t.Fatal("full C0 bypassed rejected tags or continued after failure")
			}
			var failure cbtReadFailure
			if !errors.As(err, &failure) || failure.status != 403 || strings.Contains(err.Error(), "secret") {
				t.Fatal("full C0 error did not remain safe and rejected")
			}
		})
	}
}

func TestStoreModeProviderFailureClassification(t *testing.T) {
	parent, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		ctx  context.Context
		err  error
		want bool
	}{
		{parent, cbtReadFailure{"safe", "http_rejected", 403}, true},
		{parent, cbtReadFailure{"safe", "identity_mismatch", 0}, true},
		{parent, cbtReadFailure{"safe", "invalid_response_shape", 0}, true},
		{parent, cbtReadFailure{"safe", "deadline", 0}, false},
		{t.Context(), cbtReadFailure{"safe", "deadline", 0}, true},
		{t.Context(), cbtReadFailure{"safe", "unavailable", 0}, true},
		{t.Context(), cbtReadFailure{"safe", "invalid_request", 0}, false},
		{t.Context(), context.DeadlineExceeded, false},
		{t.Context(), ErrStoreOperationsPaused, false},
		{t.Context(), ErrCBTProbeStale, false},
		{t.Context(), errors.New("local database check unavailable"), false},
	} {
		if storeModeProviderFailure(tc.ctx, tc.err) != tc.want {
			t.Fatalf("unexpected provider failure classification: %v", tc.err)
		}
	}
}
