package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestImportSourceGETTransportEvidence(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("unexpected import request")
		}
		switch r.URL.Path {
		case "/user-products/U1", "/sites/CBT/user-products-families/500":
			if r.Header.Get("X-API-Version") != "2" {
				t.Error("missing UP version header")
			}
		case "/oversize":
			fmt.Fprint(w, "\""+strings.Repeat("x", 2<<20)+"\"")
			return
		case "/large":
			fmt.Fprint(w, "\""+strings.Repeat("x", (2<<20)-64)+"\"")
			return
		case "/timeout":
			<-r.Context().Done()
			return
		}
		if status.Load() == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "0")
		}
		w.WriteHeader(int(status.Load()))
		fmt.Fprint(w, `{"id":"U1"}`)
	}))
	defer server.Close()
	s := Service{apiURL: server.URL, client: server.Client()}
	get := s.importSourceGetter(context.Background(), "synthetic")
	var raw json.RawMessage
	for _, path := range []string{"/user-products/U1", "/sites/CBT/user-products-families/500"} {
		if err := get(path, &raw); err != nil {
			t.Fatal(err)
		}
	}
	status.Store(http.StatusPartialContent)
	if err := get("/partial", &raw); !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("206 accepted: %v", err)
	}
	for _, code := range []int{401, 403, 429} {
		status.Store(int32(code))
		var remote ListingPlatformError
		if err := get("/error", &raw); !errors.As(err, &remote) || int(remote) != code {
			t.Fatalf("lost HTTP %d: %v", code, err)
		}
	}
	status.Store(http.StatusOK)
	if err := get("/oversize", &raw); !errors.Is(err, ErrListingResponse) {
		t.Fatalf("oversize response accepted: %v", err)
	}
	get = s.importSourceGetter(context.Background(), "synthetic")
	for i := 0; i < 8; i++ {
		if err := get("/large", &raw); err != nil {
			t.Fatalf("response %d below aggregate limit: %v", i, err)
		}
	}
	if err := get("/large", &raw); !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("aggregate response cap ignored: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := s.importSourceGetter(ctx, "synthetic")("/timeout", &raw); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline not propagated: %v", err)
	}
}

func TestReadImportSourceAuthorizationAndSnapshot(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var seller string
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE id=$1::uuid`, store).Scan(&seller); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var changed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected import request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/marketplace/items/MLB1":
			fmt.Fprint(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT1"}`)
		case "/marketplace/items/CBT1":
			fmt.Fprintf(w, `{"id":"CBT1","site_id":"CBT","seller_id":%s}`, seller)
		case "/marketplace/items/CBT1/migration_live_listing":
			fmt.Fprint(w, `{"item_id":"CBT1","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`)
		case "/items/CBT1/marketplace_items":
			fmt.Fprint(w, `{"item_id":"CBT1","marketplace_items":[{"item_id":"MLB1","site_id":"MLB"}]}`)
		case "/marketplace/items/CBT1/description":
			if changed.Load() {
				// Keep the requested scope authorized but change the verified
				// snapshot so the final proof must be discarded.
				if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=marketplaces || '[{"user_id":987655,"site_id":"MLM","logistic_type":"remote"}]'::jsonb WHERE id=$1::uuid`, store); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			fmt.Fprint(w, `{"plain_text":"source"}`)
		default:
			t.Errorf("unexpected import path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = server.Client()
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	if _, err := s.ReadImportSource(ctx, owner, store, scope, "MLB1"); !errors.Is(err, ErrListingTokenExpired) {
		t.Fatalf("expired token: %v", err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadImportSource(ctx, "00000000-0000-4000-8000-000000000001", store, scope, "MLB1"); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("wrong owner: %v", err)
	}
	if _, err := s.ReadImportSource(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "fulfillment"}, "MLB1"); !errors.Is(err, ErrSiteNotAuthorized) {
		t.Fatalf("wrong logistics: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("unauthorized calls reached the platform")
	}
	got, err := s.ReadImportSource(ctx, owner, store, scope, "MLB1")
	if err != nil || got.Key != (ImportSourceKey{owner, seller, "legacy", "CBT1"}) {
		t.Fatalf("authorized read: %+v, %v", got, err)
	}
	changed.Store(true)
	if got, err := s.ReadImportSource(ctx, owner, store, scope, "MLB1"); !errors.Is(err, ErrListingAuthorizationChanged) || got.Key.ID != "" {
		t.Fatalf("changed authorization returned source: %+v, %v", got, err)
	}
}

func TestImportSourceGETRequestBudget(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"id":"U1"}`)
	}))
	defer server.Close()
	s := Service{apiURL: server.URL, client: server.Client()}
	s.importSourceRequests.interval = time.Nanosecond
	get := s.importSourceGetter(context.Background(), "synthetic")
	var raw json.RawMessage
	for i := 0; i < maxImportSourceCalls; i++ {
		if err := get("/ok", &raw); err != nil {
			t.Fatalf("request %d/%d: %v", i+1, maxImportSourceCalls, err)
		}
	}
	if err := get("/must-not-run", &raw); !errors.Is(err, ErrImportSourceBudgetExceeded) {
		t.Fatalf("request budget did not fail closed: %v", err)
	}
	if got := calls.Load(); got != maxImportSourceCalls {
		t.Fatalf("upstream calls=%d, want exactly %d", got, maxImportSourceCalls)
	}
}

func TestImportSourceRequestGatePacesAndHonorsRetryAfter(t *testing.T) {
	gate := importSourceRequestGate{interval: 25 * time.Millisecond}
	ctx := context.Background()
	if err := gate.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	gate.release(http.StatusOK, "")
	started := time.Now()
	if err := gate.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	paced := time.Since(started)
	gate.release(http.StatusOK, "")
	if paced < 15*time.Millisecond {
		t.Fatalf("request pacing too short: %s", paced)
	}
	if err := gate.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	gate.release(http.StatusTooManyRequests, "1")
	started = time.Now()
	if err := gate.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	cooldown := time.Since(started)
	gate.release(http.StatusOK, "")
	if cooldown < 900*time.Millisecond {
		t.Fatalf("Retry-After cooldown too short: %s", cooldown)
	}
	now := time.Now()
	want := now.Add(10 * time.Second)
	got := importSourceRetryDeadline(want.UTC().Format(http.TimeFormat), now)
	if got.Sub(want) > time.Second || want.Sub(got) > time.Second {
		t.Fatalf("HTTP-date Retry-After mismatch: got %s want %s", got, want)
	}
}

func TestImportSourceRequestGateCancelsQueuedWaiter(t *testing.T) {
	var gate importSourceRequestGate
	if err := gate.acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer gate.release(http.StatusOK, "")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		err := gate.acquire(ctx)
		if err == nil {
			gate.release(http.StatusOK, "")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("queued waiter error=%v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("queued waiter ignored context deadline while slot remained held")
	}
}

func TestImportSourceGETSharedCooldownAndConcurrentPacing(t *testing.T) {
	var calls atomic.Int32
	starts := make(chan time.Time, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		starts <- time.Now()
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		}
		fmt.Fprint(w, `{"id":"U1"}`)
	}))
	defer server.Close()
	s := Service{apiURL: server.URL, client: server.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var raw json.RawMessage
	var remote ListingPlatformError
	if err := s.importSourceGetter(ctx, "synthetic")("/limited", &raw); !errors.As(err, &remote) || int(remote) != http.StatusTooManyRequests {
		t.Fatalf("429 not propagated: %v", err)
	}
	limitedAt := <-starts
	shortCtx, shortCancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer shortCancel()
	if err := s.importSourceGetter(shortCtx, "synthetic")("/cancelled", &raw); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cooldown cancellation: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatal("cancelled request reached upstream during cooldown")
	}
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			var body json.RawMessage
			done <- s.importSourceGetter(ctx, "synthetic")("/ok", &body)
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	first, second := <-starts, <-starts
	if first.Sub(limitedAt) < 900*time.Millisecond {
		t.Fatalf("Retry-After was not shared: %s", first.Sub(limitedAt))
	}
	if second.Sub(first) < 75*time.Millisecond {
		t.Fatalf("concurrent getters bypassed pacing: %s", second.Sub(first))
	}
	if calls.Load() != 3 {
		t.Fatalf("unexpected upstream calls: %d", calls.Load())
	}
}
