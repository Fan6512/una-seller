package meli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestImportUPTINWaitClassification(t *testing.T) {
	path := "/marketplace/items/CBT123/migration_live_listing"
	body := `{"message":"The item variations are not migrated yet"}`
	now := time.Now()
	for _, tc := range []struct {
		name, path, body, after string
		status                  int
		want                    time.Duration
	}{
		{"exact", path, body, "", 400, time.Minute},
		{"longer retry", path, body, "120", 400, 2 * time.Minute},
		{"shorter retry", path, body, "5", 400, time.Minute},
		{"over lifetime", path, body, "86401", 400, importMigrationLifetime + time.Second},
		{"overflow", path, body, "999999999999999999999999999", 400, importMigrationLifetime + time.Second},
		{"wrong path", "/marketplace/items/MLM123/migration_live_listing", body, "", 400, 0},
		{"wrong endpoint", "/marketplace/items/CBT123", body, "", 400, 0},
		{"wrong code", path, body, "", 404, 0},
		{"other message", path, `{"message":"Other bad request"}`, "", 400, 0},
		{"substring", path, `{"message":"Other: The item variations are not migrated yet"}`, "", 400, 0},
		{"malformed", path, body + "x", "", 400, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := classifyImportMigrationWait(tc.path, tc.status, []byte(tc.body), tc.after, now)
			delay, ok := importMigrationWaitDelay(err, now)
			if delay != tc.want || ok != (tc.want != 0) {
				t.Fatalf("delay=%v ok=%v err=%v", delay, ok, err)
			}
		})
	}
}

func TestImportUPTINWaitThroughListingGET(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantWait   bool
	}{
		{"exact", `{"message":"The item variations are not migrated yet"}`, true},
		{"other", `{"message":"Other bad request"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			s := Service{apiURL: server.URL, client: server.Client()}
			status, err := s.listingGET(context.Background(), "synthetic", "/marketplace/items/CBT123/migration_live_listing", nil, nil)
			if status != http.StatusBadRequest {
				t.Fatalf("status=%d", status)
			}
			delay, wait := importMigrationWaitDelay(err, time.Now())
			if wait != tc.wantWait || (wait && delay < 119*time.Second) {
				t.Fatalf("wait=%v delay=%v err=%v", wait, delay, err)
			}
			if !wait {
				var remote ListingPlatformError
				if !errors.As(err, &remote) || int(remote) != status {
					t.Fatalf("unrelated 400 changed: %v", err)
				}
			}
		})
	}
}

func TestImportMigrationPollBackoff(t *testing.T) {
	for _, tc := range []struct {
		attempts int
		minutes  int
	}{
		{0, 1}, {1, 1}, {2, 2}, {3, 4}, {4, 8}, {5, 15}, {6, 30}, {7, 30}, {1000000, 30},
	} {
		if got := importMigrationPollBackoff(tc.attempts); got != time.Duration(tc.minutes)*time.Minute {
			t.Fatalf("attempts=%d backoff=%v want=%d minutes", tc.attempts, got, tc.minutes)
		}
	}
}
