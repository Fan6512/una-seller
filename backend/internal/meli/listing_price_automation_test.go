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

func TestListingDetailRetainsDynamicPriceAutomationTag(t *testing.T) {
	var item listingDetail
	if err := json.Unmarshal([]byte(`{"id":"MLB1","site_id":"MLB","seller_id":987654,"tags":["dynamic_standard_price"]}`), &item); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["tags"]) != `["dynamic_standard_price"]` {
		t.Fatalf("platform automation tag was not persisted: %s", raw)
	}

	merged, err := mergePartialListing(raw, json.RawMessage(`{"price":12}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(merged), "dynamic_standard_price") {
		t.Fatalf("partial detail refresh discarded the automation tag: %s", merged)
	}
	cleared, err := mergePartialListing(raw, json.RawMessage(`{"tags":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cleared, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["tags"]) != "[]" {
		t.Fatalf("explicit empty tags did not clear the stale marker: %s", cleared)
	}
}

func TestGetPublishedPriceAutomationUsesOnlyDocumented404Outcomes(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := context.Background()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"MLB1", "MLB2", "MLB3", "MLB4"} {
		if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings
			(store_id,site_id,logistic_type,listing_id,details)
			VALUES ($1::uuid,'MLB','remote',$2,jsonb_build_object('id',$2::text,'seller_id','987654','cbt_item_id','CBT1'))`,
			store, id); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Errorf("unexpected request method or credentials: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/marketplace/items/MLB1/prices/automate":
			fmt.Fprint(w, `{"item_id":"MLB1","status":"ACTIVE","item_rule":{"rule_id":"INT_EXT"},"min_price":10,"max_price":20}`)
		case "/marketplace/items/MLB2/prices/automate":
			fmt.Fprint(w, `{"item_id":"MLB2","status":"INACTIVE","item_rule":{"rule_id":"INT"},"min_price":8,"max_price":18}`)
		case "/marketplace/items/MLB3/prices/automate":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"automation_not_found"}`)
		case "/marketplace/items/MLB4/prices/automate":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"item_not_found"}`)
		default:
			t.Errorf("unexpected automation path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"item_not_found"}`)
		}
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.client = server.Client()

	for _, check := range []struct {
		id, state, status string
	}{
		{"MLB1", "protected", "ACTIVE"},
		{"MLB2", "protected", "INACTIVE"},
		{"MLB3", "inactive", ""},
		{"MLB4", "not_applicable", ""},
	} {
		got, err := s.GetPublishedPriceAutomation(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, check.id)
		if err != nil || got.State != check.state || got.ItemID != check.id || got.CheckedAt.IsZero() {
			t.Fatalf("%s: result=%+v err=%v", check.id, got, err)
		}
		if check.status != "" && (got.Automation == nil || got.Automation.Status != check.status) {
			t.Fatalf("%s: automation=%+v, want status %s", check.id, got.Automation, check.status)
		}
		if check.status == "" && got.Automation != nil {
			t.Fatalf("%s: unexpected automation payload: %+v", check.id, got.Automation)
		}
	}

	if _, err := s.GetPublishedPriceAutomation(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, "MLB999"); !errors.Is(err, ErrListingPriceAutomationListingMissing) {
		t.Fatalf("uncached listing must not reach platform: %v", err)
	}
	if _, err := s.GetPublishedPriceAutomation(ctx, "00000000-0000-4000-8000-000000000001", store,
		ListingScope{Site: "MLB", Logistic: "remote"}, "MLB1"); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("cross-owner lookup was permitted: %v", err)
	}
	if _, err := s.GetPublishedPriceAutomation(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, "../bad"); !errors.Is(err, ErrListingResponse) {
		t.Fatalf("invalid listing id was accepted: %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("unauthorized or missing listing reached the platform: calls=%d", calls.Load())
	}
}

func TestListingPriceAutomationUnknown404RemainsPlatformError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":"not_found"}`)
	}))
	defer server.Close()
	s := Service{apiURL: server.URL, client: server.Client()}
	var result ListingPriceAutomation
	_, err := s.listingGET(context.Background(), "synthetic", "/marketplace/items/MLB1/prices/automate", &result, nil)
	var platform ListingPlatformError
	if !errors.As(err, &platform) || int(platform) != http.StatusNotFound {
		t.Fatalf("unrecognized 404 was treated as a safe no-automation result: %v", err)
	}
}

func TestListingTagsMalformedDetailDoesNotLosePositiveEvidence(t *testing.T) {
	cases := []struct {
		name, fragment, wantJSON, wantMerged string
	}{
		{"missing", "", "null", `["dynamic_standard_price"]`},
		{"null", `,"tags":null`, "null", `["dynamic_standard_price"]`},
		{"object", `,"tags":{"bad":true}`, "null", `["dynamic_standard_price"]`},
		{"string", `,"tags":"dynamic_standard_price"`, "null", `["dynamic_standard_price"]`},
		{"mixed_negative", `,"tags":["other",123,null]`, "null", `["dynamic_standard_price"]`},
		{"mixed_positive", `,"tags":[{},null,"dynamic_standard_price",42]`, `["dynamic_standard_price"]`, `["dynamic_standard_price"]`},
		{"explicit_clear", `,"tags":[]`, "[]", "[]"},
		{"valid_nonempty", `,"tags":["other"]`, `["other"]`, `["other"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, status := range []int{http.StatusOK, http.StatusPartialContent} {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(status)
					fmt.Fprintf(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"title":"Valid title","price":12%s}`, tc.fragment)
				}))
				s := Service{apiURL: server.URL, client: server.Client()}
				item, reason, err := s.fetchListingDetail(context.Background(), "synthetic", "987654", ListingScope{Site: "MLB", Logistic: "remote"}, "MLB1", &listingGETTiming{})
				server.Close()
				if err != nil || reason != "" || item.Title == nil || *item.Title != "Valid title" || string(item.Price) != "12" || item.Partial != (status == http.StatusPartialContent) {
					t.Fatalf("auxiliary tags invalidated detail: %+v %q %v", item, reason, err)
				}
				raw, err := json.Marshal(item)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(raw, &fields); err != nil || string(fields["tags"]) != tc.wantJSON {
					t.Fatalf("normalized tags = %s, want %s, err=%v", fields["tags"], tc.wantJSON, err)
				}
				merged, err := mergePartialListing(json.RawMessage(`{"tags":["dynamic_standard_price"]}`), raw)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(merged, &fields); err != nil || string(fields["tags"]) != tc.wantMerged {
					t.Fatalf("merged tags = %s, want %s, err=%v", fields["tags"], tc.wantMerged, err)
				}
			}
		})
	}
}

func waitPriceAutomationWaiters(t *testing.T, g *priceAutomationReadGroup, key priceAutomationReadKey, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		g.mu.Lock()
		f := g.flights[key]
		got := 0
		if f != nil {
			got = f.waiters
		}
		g.mu.Unlock()
		if got == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("did not observe %d waiting callers", want)
}

func TestPriceAutomationReadGroupSharesOnlyOverlappingReads(t *testing.T) {
	var group priceAutomationReadGroup
	var calls atomic.Int32
	key := priceAutomationReadKey{owner: "owner", store: "store", listing: "MLB1"}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	firstCtx, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	release := make(chan struct{})
	run := func(ctx context.Context) (ListingPriceAutomationResult, error) {
		calls.Add(1)
		select {
		case <-ctx.Done():
			return ListingPriceAutomationResult{}, ctx.Err()
		case <-release:
			return ListingPriceAutomationResult{State: "inactive"}, nil
		}
	}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := group.read(firstCtx, key, run)
		first <- err
	}()
	waitPriceAutomationWaiters(t, &group, key, 1)
	go func() {
		result, err := group.read(ctx, key, run)
		if err == nil && result.State != "inactive" {
			err = errors.New("unexpected shared result")
		}
		second <- err
	}()
	waitPriceAutomationWaiters(t, &group, key, 2)
	cancelFirst()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first waiter: %v", err)
	}
	close(release)
	if err := <-second; err != nil || calls.Load() != 1 {
		t.Fatalf("surviving waiter: %v, calls=%d", err, calls.Load())
	}
	if _, err := group.read(ctx, key, run); err != nil || calls.Load() != 2 {
		t.Fatalf("completed result was cached: %v, calls=%d", err, calls.Load())
	}
}

func TestPriceAutomationReadGroupBoundsAndCancelsAbandonedReads(t *testing.T) {
	var group priceAutomationReadGroup
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	finished := make(chan struct{}, maxPriceAutomationPending)
	run := func(ctx context.Context) (ListingPriceAutomationResult, error) {
		<-ctx.Done()
		finished <- struct{}{}
		return ListingPriceAutomationResult{}, ctx.Err()
	}
	results := make(chan error, maxPriceAutomationPending)
	for i := 0; i < maxPriceAutomationPending; i++ {
		key := priceAutomationReadKey{listing: fmt.Sprint(i)}
		go func() {
			_, err := group.read(callCtx, key, run)
			results <- err
		}()
		waitPriceAutomationWaiters(t, &group, key, 1)
	}
	_, err := group.read(ctx, priceAutomationReadKey{listing: "overflow"}, run)
	var platform ListingPlatformError
	if !errors.As(err, &platform) || int(platform) != http.StatusTooManyRequests {
		t.Fatalf("pending capacity not enforced: %v", err)
	}
	cancel()
	for i := 0; i < maxPriceAutomationPending; i++ {
		select {
		case err := <-results:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("waiter cancellation: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("waiter stuck")
		}
		select {
		case <-finished:
		case <-ctx.Done():
			t.Fatal("abandoned provider request not canceled")
		}
	}
}

func TestPriceAutomation429SetsCooldownWithoutRetry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	s := Service{apiURL: server.URL, client: server.Client()}
	_, err := s.readPriceAutomation(context.Background(), "synthetic", "MLB1")
	var platform ListingPlatformError
	if !errors.As(err, &platform) || int(platform) != http.StatusTooManyRequests {
		t.Fatalf("429 not preserved: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	release, _, err := s.priceAutomationGate.acquire(ctx)
	if release != nil {
		release()
	}
	if !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 1 {
		t.Fatalf("cooldown not respected or automatic retry: %v, calls=%d", err, calls.Load())
	}
}

func TestPriceAutomationAuthorizationKeyMirrorsReadFence(t *testing.T) {
	expires := time.Now().UTC().Truncate(time.Microsecond)
	base := tokenSnapshot{sellerID: "merchant", status: "connected", marketsStatus: "verified", accessCipher: []byte("access"), marketsJSON: []byte("markets"), expires: &expires}
	original := priceAutomationAuthorization(base)
	changes := []struct {
		name string
		edit func(*tokenSnapshot)
	}{
		{"merchant", func(row *tokenSnapshot) { row.sellerID = "other" }},
		{"status", func(row *tokenSnapshot) { row.status = "disconnected" }},
		{"markets_status", func(row *tokenSnapshot) { row.marketsStatus = "unknown" }},
		{"access_cipher", func(row *tokenSnapshot) { row.accessCipher = []byte("other") }},
		{"markets", func(row *tokenSnapshot) { row.marketsJSON = []byte("other") }},
		{"expiry", func(row *tokenSnapshot) { value := expires.Add(time.Microsecond); row.expires = &value }},
		{"missing_expiry", func(row *tokenSnapshot) { row.expires = nil }},
	}
	for _, change := range changes {
		t.Run(change.name, func(t *testing.T) {
			current := base
			change.edit(&current)
			if priceAutomationAuthorization(current) == original {
				t.Fatal("changed authorization reused the old read key")
			}
		})
	}
	equivalent := base
	sameInstant := expires.In(time.FixedZone("UTC+8", 8*60*60))
	equivalent.expires = &sameInstant
	if priceAutomationAuthorization(equivalent) != original {
		t.Fatal("same database instant produced a different authorization key")
	}
}

func TestPublishedPriceAutomationDoesNotShareAcrossExpiryChange(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings
		(store_id,site_id,logistic_type,listing_id,details)
		VALUES ($1::uuid,'MLB','remote','MLB1','{"id":"MLB1","seller_id":"987654"}')`, store); err != nil {
		t.Fatal(err)
	}
	firstStarted := make(chan struct{})
	secondStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/items/MLB1/prices/automate" ||
			r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Errorf("unexpected provider request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch calls.Add(1) {
		case 1:
			close(firstStarted)
			select {
			case <-releaseFirst:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"automation_not_found"}`)
		case 2:
			close(secondStarted)
			fmt.Fprint(w, `{"item_id":"MLB1","status":"ACTIVE"}`)
		default:
			t.Error("unexpected additional provider request")
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	s.apiURL, s.client = server.URL, server.Client()
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	type outcome struct {
		result ListingPriceAutomationResult
		err    error
	}
	first, second := make(chan outcome, 1), make(chan outcome, 1)
	go func() {
		result, err := s.GetPublishedPriceAutomation(ctx, owner, store, scope, "MLB1")
		first <- outcome{result, err}
	}()
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("first provider request did not start")
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET access_token_expires_at=access_token_expires_at+interval '1 minute' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	go func() {
		result, err := s.GetPublishedPriceAutomation(ctx, owner, store, scope, "MLB1")
		second <- outcome{result, err}
	}()
	// The new snapshot must dispatch its own GET while the old one is blocked.
	select {
	case <-secondStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("new authorization joined the old in-flight read")
	}
	close(releaseFirst)
	select {
	case got := <-second:
		if got.err != nil || got.result.State != "protected" {
			t.Fatalf("new snapshot did not receive its own protected observation: %+v %v", got.result, got.err)
		}
	case <-ctx.Done():
		t.Fatal("new snapshot did not finish")
	}
	select {
	case got := <-first:
		if !errors.Is(got.err, ErrListingAuthorizationChanged) || got.result.State != "" {
			t.Fatalf("old snapshot returned stale observation: %+v %v", got.result, got.err)
		}
	case <-ctx.Done():
		t.Fatal("old snapshot did not finish")
	}
	if calls.Load() != 2 {
		t.Fatalf("provider calls=%d, want 2", calls.Load())
	}
}
