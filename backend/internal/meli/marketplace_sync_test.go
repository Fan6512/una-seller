package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCBTMarketplaceAdditionsDisplayAndStrictC0(t *testing.T) {
	auth := AuthorizedStore{SellerID: "9000", AccessToken: "fixture-token", Verified: true}
	for i, site := range []string{"MLM", "MLB", "MCO", "MLC", "MLA"} {
		auth.Markets = append(auth.Markets, Marketplace{UserID: json.Number(fmt.Sprint(1000 + i)), SiteID: site, LogisticType: "remote"})
	}
	trueValue := true
	var entries []cbtMarketplaceEntry
	for _, m := range auth.Markets {
		entries = append(entries, cbtMarketplaceEntry{Marketplace: m, BusinessModel: "CBT CN International Drop Shipping", PricingModel: "net_proceeds", UserProduct: &trueValue})
	}
	newEntry := cbtMarketplaceEntry{Marketplace: Marketplace{UserID: "2000", SiteID: "MPE", LogisticType: "remote"}}
	entries = append(entries, newEntry)
	for _, kind := range []string{"add", "same", "wrong_parent", "wrong_top_site", "changed_child", "removed", "duplicate", "bad_site", "bad_logistic", "bad_child"} {
		t.Run(kind, func(t *testing.T) {
			payload := append([]cbtMarketplaceEntry(nil), entries...)
			parent, site := auth.SellerID, "CBT"
			switch kind {
			case "same":
				payload = payload[:5]
			case "wrong_parent":
				parent = "9999"
			case "wrong_top_site":
				site = "MLM"
			case "changed_child":
				payload[0].UserID = "9999"
			case "removed":
				payload = payload[1:]
			case "duplicate":
				payload[5] = payload[0]
			case "bad_site":
				payload[5].SiteID = "MP|"
			case "bad_logistic":
				payload[5].LogisticType = "remote|x"
			case "bad_child":
				payload[5].UserID = "0"
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Error("unexpected request")
				}
				switch r.URL.Path {
				case "/users/me":
					fmt.Fprint(w, `{"id":9000,"site_id":"CBT","status":{"sell":{"allow":true}}}`)
				case "/users/9000":
					fmt.Fprint(w, `{"id":9000,"site_id":"CBT","tags":["user_product_seller"]}`)
				case "/marketplace/users/9000":
					_ = json.NewEncoder(w).Encode(map[string]any{"user_id": json.Number(parent), "site_id": site, "marketplaces": payload})
				default:
					t.Error("unexpected path")
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			s := &Service{client: server.Client(), apiURL: server.URL}
			display, err := s.collectStoreModeEvidence(t.Context(), auth, func() error { return nil })
			full, fullErr := s.collectPublicationEvidence(t.Context(), auth)
			if calls.Load() != 5 {
				t.Fatalf("unexpected GET count %d", calls.Load())
			}
			switch kind {
			case "add", "same":
				if err != nil || len(display.Sites) != 5 || display.Mode != publicationUnverified {
					t.Fatalf("old display scope not retained: %v", err)
				}
				for _, proof := range display.Sites {
					if proof.SiteID == "MPE" || proof.UserProduct != "enabled" {
						t.Fatal("display granted unknown site or lost existing evidence")
					}
				}
				if kind == "add" && (!errors.Is(fullErr, ErrCBTMarketplaceAdditions) || cbtReadCategory(fullErr) != "marketplace_additions_pending" || len(full.Sites) != 0) {
					t.Fatal("C0 expanded automatically")
				}
				if kind == "same" && (fullErr != nil || full.Mode != "standard_up" || len(full.Sites) != 5) {
					t.Fatalf("exact C0 no longer works: %v", fullErr)
				}
			default:
				if err == nil || fullErr == nil || cbtReadCategory(err) != "identity_mismatch" || len(display.Sites) != 0 || len(full.Sites) != 0 {
					t.Fatal("invalid mapping accepted")
				}
			}
		})
	}
}

func TestSyncMarketplaceAdditionsPG(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const initial = `[{"user_id":1001,"site_id":"MLM","logistic_type":"remote"},{"user_id":1002,"site_id":"MLB","logistic_type":"remote"},{"user_id":1003,"site_id":"MCO","logistic_type":"remote"},{"user_id":1004,"site_id":"MLC","logistic_type":"remote"},{"user_id":1005,"site_id":"MLA","logistic_type":"remote"}]`
	var seller string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET marketplaces=$2::jsonb,access_token_expires_at=now()+interval '2 hours',read_only_protection=true,publication_enabled=false WHERE id=$1 RETURNING seller_id`, store, initial).Scan(&seller); err != nil {
		t.Fatal(err)
	}
	currentGeneration := func() string {
		t.Helper()
		var g string
		if err := db.QueryRow(ctx, "SELECT procurement_generation::text FROM app.meli_store_connections WHERE id=$1", store).Scan(&g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	var calls atomic.Int32
	// The sole remote operation is a mock GET. A drift simulated while it
	// is in flight must fence the local update.
	var drift atomic.Bool
	var invalid atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/users/"+seller || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected API request")
			w.WriteHeader(400)
			return
		}
		if drift.Load() {
			if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1`, store); err != nil {
				t.Error("fixture drift failed")
				w.WriteHeader(500)
				return
			}
		}
		if invalid.Load() {
			fmt.Fprintf(w, `{"user_id":%s,"site_id":"CBT","marketplaces":[{"user_id":1001,"site_id":"MLM","logistic_type":"remote"}]}`, seller)
			return
		}
		fmt.Fprintf(w, `{"user_id":%s,"site_id":"CBT","marketplaces":%s,{"user_id":2000,"site_id":"MPE","logistic_type":"remote"}]}`, seller, initial[:len(initial)-1])
	}))
	defer server.Close()
	s.apiURL, s.client = server.URL, server.Client()
	before, err := s.snapshot(ctx, owner, store)
	if err != nil {
		t.Fatal(err)
	}
	reset := func() {
		// Only mock test cleanup, not a production bypass. Make each test
		// attempt independent while retaining the service's exact gates.
		s.probeMu.Lock()
		delete(s.probeNext, seller)
		s.probeMu.Unlock()
		if _, err := db.Exec(ctx, `DELETE FROM app.meli_cbt_read_leases WHERE store_id=$1`, store); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SyncMarketplaceAdditions(ctx, "99999999-9999-4999-8999-999999999999", store); !errors.Is(err, ErrStoreNotFound) || calls.Load() != 0 {
		t.Fatal("cross-owner request admitted")
	}
	// Reproduce mutations after a shared lease was successfully acquired,
	// but before the real sync mapping dispatch boundary. No provider GET
	// is allowed even when operations_enabled is unchanged.
	auth, err := s.accessFromSnapshot(owner, before)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.claimCBTReadLease(ctx, owner, store, auth, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SyncMarketplaceAdditions(ctx, owner, store); !errors.Is(err, ErrCBTProbeCooldown) || calls.Load() != 0 {
		t.Fatal("synchronization overlapped an existing shared C0 lease")
	}
	reset()
	for _, tc := range []struct {
		name, driftSQL, restoreSQL string
		restore                    []any
		want                       error
	}{
		{"expiry", `UPDATE app.meli_store_connections SET access_token_expires_at=access_token_expires_at+interval '1 minute' WHERE id=$1`,
			`UPDATE app.meli_store_connections SET access_token_expires_at=$2 WHERE id=$1`, []any{store, before.expires}, ErrCBTProbeStale},
		{"token", `UPDATE app.meli_store_connections SET access_token_ciphertext=decode('0102','hex') WHERE id=$1`,
			`UPDATE app.meli_store_connections SET access_token_ciphertext=$2 WHERE id=$1`, []any{store, before.accessCipher}, ErrCBTProbeStale},
		{"mapping", `UPDATE app.meli_store_connections SET marketplaces='[]'::jsonb WHERE id=$1`,
			`UPDATE app.meli_store_connections SET marketplaces=$2::jsonb WHERE id=$1`, []any{store, string(before.marketsJSON)}, ErrCBTProbeStale},
		{"lease_replaced", `UPDATE app.meli_cbt_read_leases SET lease_id=gen_random_uuid() WHERE store_id=$1`,
			"", nil, ErrCBTProbeStale},
		{"lease_expired", `UPDATE app.meli_cbt_read_leases SET lease_until=clock_timestamp()-interval '1 second' WHERE store_id=$1`,
			"", nil, ErrCBTProbeStale},
		{"paused", `UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1`,
			`UPDATE app.meli_store_connections SET operations_enabled=true WHERE id=$1`, []any{store}, ErrStoreOperationsPaused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reset()
			defer reset()
			lease, err := s.claimCBTReadLease(ctx, owner, store, auth, 30)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, tc.driftSQL, store); err != nil {
				t.Fatal(err)
			}
			if tc.restoreSQL != "" {
				defer func() {
					if _, err := db.Exec(ctx, tc.restoreSQL, tc.restore...); err != nil {
						t.Fatal(err)
					}
				}()
			}
			_, err = s.readMarketplaceSyncMapping(ctx, owner, store, auth, before.expires, lease)
			if !errors.Is(err, tc.want) || calls.Load() != 0 {
				t.Fatalf("drift at dispatch did not fence GET: calls=%d err=%v", calls.Load(), err)
			}
		})
	}
	drift.Store(true)
	if n, err := s.SyncMarketplaceAdditions(ctx, owner, store); n != 0 || err == nil {
		t.Fatal("pause during API read allowed update")
	}
	if _, err := s.SyncMarketplaceAdditions(ctx, owner, store); !errors.Is(err, ErrStoreOperationsPaused) || calls.Load() != 1 {
		t.Fatal("paused store sent another GET")
	}
	drift.Store(false)
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET operations_enabled=true WHERE id=$1`, store); err != nil {
		t.Fatal(err)
	}
	reset()
	invalid.Store(true)
	beforeRejected := currentGeneration()
	if n, err := s.SyncMarketplaceAdditions(ctx, owner, store); n != 0 || !errors.Is(err, ErrCBTMarketplaceMismatch) {
		t.Fatal("non-additive response allowed update")
	}
	after, err := s.snapshot(ctx, owner, store)
	if err != nil || !bytes.Equal(before.marketsJSON, after.marketsJSON) {
		t.Fatal("rejected response changed mapping")
	}
	if currentGeneration() != beforeRejected {
		t.Fatal("rejected mapping changed procurement generation")
	}
	reset()
	invalid.Store(false)
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_cbt_c0_evidence(store_id,owner_user_id,publication_mode,evidence,checked_at) VALUES($1,$2,'standard_up','{}'::jsonb,now())`, store, owner); err != nil {
		t.Fatal(err)
	}
	beforeAddition := currentGeneration()
	n, err := s.SyncMarketplaceAdditions(ctx, owner, store)
	if err != nil || n != 1 || calls.Load() != 3 {
		t.Fatalf("verified additive sync failed or sent unexpected requests: n=%d calls=%d err=%v", n, calls.Load(), err)
	}
	after, err = s.snapshot(ctx, owner, store)
	if err != nil || !bytes.Equal(before.accessCipher, after.accessCipher) || !bytes.Equal(before.refreshCipher, after.refreshCipher) || !before.expires.Equal(*after.expires) {
		t.Fatal("synchronization changed credentials")
	}
	var markets []Marketplace
	if err := json.Unmarshal(after.marketsJSON, &markets); err != nil || len(markets) != 6 || markets[5].SiteID != "MPE" {
		t.Fatal("new site not saved")
	}
	var count int
	var readOnly, publication, checked bool
	if err := db.QueryRow(ctx, `SELECT read_only_protection,publication_enabled,marketplaces_checked_at IS NOT NULL,
 (SELECT count(*) FROM app.meli_cbt_c0_evidence WHERE store_id=$1) FROM app.meli_store_connections WHERE id=$1`, store).Scan(&readOnly, &publication, &checked, &count); err != nil || !readOnly || publication || !checked || count != 0 {
		t.Fatal("policy changed or old C0 proof remained")
	}
	afterAddition := currentGeneration()
	if afterAddition == beforeAddition {
		t.Fatal("verified marketplace addition did not rotate procurement generation")
	}
	reset()
	if n, err := s.SyncMarketplaceAdditions(ctx, owner, store); n != 0 || err != nil || calls.Load() != 4 {
		t.Fatalf("identical sync was not a no-op: %v", err)
	}
	if currentGeneration() != afterAddition {
		t.Fatal("identical mapping sync rotated procurement generation")
	}
}
