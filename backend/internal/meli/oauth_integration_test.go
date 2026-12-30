package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"

	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOAuthAuthorizationAndStoreIsolation(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PostgreSQL integration requires TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}

	// Both seller and owner IDs are synthetic and unique per test run.
	var owner1, owner2 string
	if err := db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&owner1); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&owner2); err != nil {
		t.Fatal(err)
	}
	sellerID := strconv.FormatInt(time.Now().UnixNano(), 10)
	const accessToken = "fake-access-token"
	const refreshToken = "fake-refresh-token"
	const callback = "https://example.test" + CallbackPath

	var challenge, sellerSite atomic.Value
	var autoTagCalls, mappingCalls, selfCalls atomic.Int32
	var failAuto, addAfterGrant atomic.Bool
	var modeFailure atomic.Int32
	var afterSelf atomic.Pointer[func()]
	sellerSite.Store("CBT")
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				http.Error(w, "incorrect token request", 400)
				return
			}
			if err := r.ParseForm(); err != nil ||
				r.PostForm.Get("client_id") != "client_test" ||
				r.PostForm.Get("client_secret") != "server-secret" ||
				r.PostForm.Get("redirect_uri") != callback ||
				r.PostForm.Get("code") != "code_test" {
				http.Error(w, "bad grant", 400)
				return
			}
			verifier := r.PostForm.Get("code_verifier")
			proof := sha256.Sum256([]byte(verifier))
			if verifier == "" || base64.RawURLEncoding.EncodeToString(proof[:]) != challenge.Load() {
				http.Error(w, "incorrect PKCE proof", 400)
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"fake-access-token","refresh_token":"fake-refresh-token","expires_in":10800}`))
		case "/users/me":
			selfCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+accessToken {
				http.Error(w, "invalid token", 401)
				return
			}
			if hook := afterSelf.Swap(nil); hook != nil {
				(*hook)()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": json.Number(sellerID), "nickname": "Synthetic CBT Seller", "site_id": sellerSite.Load(), "status": map[string]any{"sell": map[string]bool{"allow": true}}})
		case "/users/" + sellerID:
			autoTagCalls.Add(1)
			if failAuto.Load() {
				http.Error(w, "synthetic denied tags", http.StatusForbidden)
				return
			}
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+accessToken {
				t.Error("automatic C0 must use the authorized read-only request")
			}
			_, _ = w.Write([]byte(`{"tags":["user_product_seller"]}`))
		case "/marketplace/users/" + sellerID:
			mappingCalls.Add(1)
			switch status := modeFailure.Load(); status {
			case 0:
			case -1:
				<-r.Context().Done()
				return
			case 200:
				_, _ = w.Write([]byte("synthetic bad JSON"))
				return
			default:
				http.Error(w, "synthetic mapping failure", int(status))
				return
			}
			if r.Header.Get("Authorization") != "Bearer "+accessToken {
				http.Error(w, "invalid marketplace token", http.StatusUnauthorized)
				return
			}
			markets := []map[string]any{
				{"user_id": 123456, "site_id": "MLM", "logistic_type": "remote", "business_model": "CBT CN International Drop Shipping", "user_product": true},
				{"user_id": 345678, "site_id": "MLM", "logistic_type": "fulfillment", "business_model": "CBT CN Fulfillment", "user_product": true},
			}
			if addAfterGrant.Load() {
				markets = append(markets, map[string]any{"user_id": 567890, "site_id": "MLB", "logistic_type": "remote", "business_model": "CBT CN International Drop Shipping", "user_product": true})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"user_id":      json.Number(sellerID),
				"site_id":      "CBT",
				"marketplaces": markets,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()

	secret := base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	service, err := NewService(db, Config{
		ClientID: "client_test", ClientSecret: "server-secret", RedirectURI: callback,
		TokenEncryptionKey: secret, PKCE: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	service.apiURL = mock.URL

	authorization, err := service.Start(ctx, owner1)
	if err != nil {
		t.Fatal(err)
	}
	u, err := urlParse(authorization)
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("client_id") != "client_test" ||
		u.Query().Get("redirect_uri") != callback ||
		u.Query().Get("code_challenge_method") != "S256" {
		t.Fatal("authorization URL missing expected parameters")
	}
	state := u.Query().Get("state")
	challenge.Store(u.Query().Get("code_challenge"))
	if len(state) < 40 || challenge.Load() == "" {
		t.Fatal("missing CSRF state or PKCE challenge")
	}

	store, err := service.Complete(ctx, state, "code_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if store.SellerID != sellerID || store.Nickname != "Synthetic CBT Seller" || store.Status != "connected" {
		t.Fatalf("store data mismatch: %+v", store)
	}
	if store.MarketsStatus != "verified" || len(store.Marketplaces) != 2 ||
		store.Marketplaces[0].SiteID != "MLM" || store.Marketplaces[0].UserID.String() != "123456" ||
		store.Marketplaces[1].SiteID != "MLM" || store.Marketplaces[1].UserID.String() != "345678" {
		t.Fatalf("CBT parent/child marketplace mapping missing: %+v", store)
	}
	if store.OperationMode != "mixed" || store.ListingMode != "up" {
		t.Fatalf("binding did not separate operation and listing modes: %+v", store)
	}
	if autoTagCalls.Load() != 1 || store.PublicationEvidence == nil || store.PublicationMode != "undetermined" {
		t.Fatalf("new grant did not automatically probe exactly once: calls=%d mode=%s", autoTagCalls.Load(), store.PublicationMode)
	}
	if store.OperationModeStatus != "verified" || store.OperationModeCheckedAt == nil {
		t.Fatal("grant did not persist independent current evidence")
	}
	baselineStores, err := service.List(ctx, owner1)
	if err != nil || len(baselineStores) != 1 || baselineStores[0].PublicationModeCheckedAt == nil {
		t.Fatalf("missing persisted publication baseline: %+v %v", baselineStores, err)
	}
	// The exact post-grant path sees a newly added official site after the
	// authorization mapping was saved. It must not manufacture C0 evidence
	// or spend a display-mode retry; verified prior evidence stays intact.
	addAfterGrant.Store(true)
	grantAuth, err := service.RequireStoreConnection(ctx, owner1, store.ID)
	if err != nil {
		t.Fatal(err)
	}
	equalTime := func(a, b *time.Time) bool {
		return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
	}
	for _, fixture := range []struct {
		name, change string
	}{
		{"v2_verified", ""},
		{"v1_verified", "UPDATE app.meli_store_mode_checks SET evidence_version=1 WHERE store_id=$1::uuid"},
		{"v1_failed", "UPDATE app.meli_store_mode_checks SET state='failed',attempt_count=3,retry_at=now()+interval '15 minutes',checked_at=NULL,sites=NULL WHERE store_id=$1::uuid"},
		{"v1_paused", "UPDATE app.meli_store_mode_checks SET state='paused',attempt_count=5,retry_at=NULL WHERE store_id=$1::uuid"},
		{"no_prior", "DELETE FROM app.meli_store_mode_checks WHERE store_id=$1::uuid"},
	} {
		if fixture.change != "" {
			if _, err := db.Exec(ctx, fixture.change, store.ID); err != nil {
				t.Fatal(err)
			}
		}
		prior, err := readStoreModeRecord(ctx, db, owner1, store.ID)
		if err != nil {
			t.Fatal(err)
		}
		selfBefore, tagsBefore, mappingBefore := selfCalls.Load(), autoTagCalls.Load(), mappingCalls.Load()
		proof, err := service.probeAfterAuthorization(ctx, owner1, store.ID, grantAuth)
		if !errors.Is(err, ErrCBTMarketplaceAdditions) || len(proof.Sites) != 0 ||
			selfCalls.Load() != selfBefore+1 || autoTagCalls.Load() != tagsBefore+1 || mappingCalls.Load() != mappingBefore+1 {
			t.Fatalf("additive grant did not retain strict C0: %v", err)
		}
		rec, err := readStoreModeRecord(ctx, db, owner1, store.ID)
		if err != nil || rec.scopeKey != prior.scopeKey || rec.version != prior.version ||
			rec.state != prior.state || rec.attemptCount != prior.attemptCount ||
			!bytes.Equal(rec.sitesJSON, prior.sitesJSON) || !equalTime(rec.checkedAt, prior.checkedAt) ||
			!equalTime(rec.retryAt, prior.retryAt) || rec.leaseUntil != nil {
			t.Fatalf("%s additive grant changed predecessor mode evidence or budget: %v prior=%+v got=%+v", fixture.name, err, prior, rec)
		}
		unchanged, err := service.List(ctx, owner1)
		if err != nil || len(unchanged) != 1 || unchanged[0].PublicationModeCheckedAt == nil ||
			!unchanged[0].PublicationModeCheckedAt.Equal(*baselineStores[0].PublicationModeCheckedAt) || len(unchanged[0].Marketplaces) != 2 ||
			(prior.state == "verified" && (unchanged[0].OperationModeStatus != "verified" || !equalTime(unchanged[0].OperationModeCheckedAt, prior.checkedAt))) {
			t.Fatal("additive grant altered C0 evidence or authorized mapping")
		}
		if _, err := service.probeAfterAuthorization(ctx, owner1, store.ID, grantAuth); !errors.Is(err, ErrCBTProbeCooldown) || mappingCalls.Load() != mappingBefore+1 {
			t.Fatalf("additive grant bypassed shared read lease: %v", err)
		}
		if _, err := db.Exec(ctx, "UPDATE app.meli_cbt_read_leases SET lease_until=now()-interval '1 second' WHERE store_id=$1::uuid", store.ID); err != nil {
			t.Fatal(err)
		}
	}
	addAfterGrant.Store(false)
	before := mappingCalls.Load()
	beforeTags, beforeSelf := autoTagCalls.Load(), selfCalls.Load()
	failAuto.Store(true)
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "verified" {
		t.Fatalf("historical store automatic verification: %s %v", got, err)
	}
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "verified" || mappingCalls.Load() != before+1 {
		t.Fatalf("persisted evidence triggered another provider read: %s %v", got, err)
	}
	if selfCalls.Load() != beforeSelf+1 || autoTagCalls.Load() != beforeTags {
		t.Fatal("independent display must perform exactly two GETs, even when the tags endpoint is denied")
	}
	failAuto.Store(false)
	if _, err := service.EnsureStoreMode(ctx, owner2, store.ID); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("another owner could verify store: %v", err)
	}
	reloaded, err := service.List(ctx, owner1)
	if err != nil || len(reloaded) != 1 || reloaded[0].OperationModeStatus != "verified" ||
		reloaded[0].PublicationModeCheckedAt == nil || !reloaded[0].PublicationModeCheckedAt.Equal(*baselineStores[0].PublicationModeCheckedAt) {
		t.Fatalf("automatic operating check changed original publication evidence: %+v %v", reloaded, err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM app.meli_store_mode_checks WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	modeFailure.Store(429)
	before = mappingCalls.Load()
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "failed" {
		t.Fatalf("failed read not persisted: %s %v", got, err)
	}
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "failed" || mappingCalls.Load() != before+1 {
		t.Fatalf("failure backoff bypassed: %s %v", got, err)
	}
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_mode_checks SET retry_at=now()-interval '1 second' WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	modeFailure.Store(0)
	// A user exit after an actual historic 429 must preserve its exact count
	// and retry timestamp, not consume attempt two or revive an old lease.
	priorFailure, err := readStoreModeRecord(ctx, db, owner1, store.ID)
	if err != nil || priorFailure.state != "failed" || priorFailure.attemptCount != 1 || priorFailure.retryAt == nil {
		t.Fatal("missing prior 429 evidence")
	}
	expireReadLease := func() {
		if _, err := db.Exec(ctx, "UPDATE app.meli_cbt_read_leases SET lease_until=now()-interval '1 second' WHERE store_id=$1::uuid", store.ID); err != nil {
			t.Fatal(err)
		}
	}
	cancelProbe, stopProbe := context.WithCancel(ctx)
	exitPage := func() { stopProbe() }
	afterSelf.Store(&exitPage)
	beforeSelf, before = selfCalls.Load(), mappingCalls.Load()
	if _, err := service.EnsureStoreMode(cancelProbe, owner1, store.ID); !errors.Is(err, context.Canceled) || selfCalls.Load() != beforeSelf+1 || mappingCalls.Load() != before {
		t.Fatalf("page cancellation did not stop mapping: %v", err)
	}
	restored, err := readStoreModeRecord(ctx, db, owner1, store.ID)
	if err != nil || restored.state != "failed" || restored.attemptCount != 1 || restored.retryAt == nil || !restored.retryAt.Equal(*priorFailure.retryAt) {
		t.Fatalf("local cancellation erased or consumed historic failure: %+v", restored)
	}
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "pending" || selfCalls.Load() != beforeSelf+1 {
		t.Fatal("neutral cancellation bypassed shared read lease")
	}
	expireReadLease()
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "verified" {
		t.Fatalf("backoff recovery: %s %v", got, err)
	}
	// A pause committed while the first actual provider GET is in flight must
	// prevent the mapping GET, not just reject its persisted result afterwards.
	if _, err := db.Exec(ctx, "DELETE FROM app.meli_store_mode_checks WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	pause := func() {
		if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1::uuid", store.ID); err != nil {
			t.Error("fixture pause failed")
		}
	}
	afterSelf.Store(&pause)
	beforeSelf, before = selfCalls.Load(), mappingCalls.Load()
	if _, err := service.EnsureStoreMode(ctx, owner1, store.ID); !errors.Is(err, ErrStoreOperationsPaused) || selfCalls.Load() != beforeSelf+1 || mappingCalls.Load() != before {
		t.Fatalf("pause during first read did not fence the mapping dispatch: %v", err)
	}
	restored, err = readStoreModeRecord(ctx, db, owner1, store.ID)
	if err != nil || restored.state != "" {
		t.Fatal("new local pause spent an attempt")
	}
	if _, err := service.EnsureStoreMode(ctx, owner1, store.ID); !errors.Is(err, ErrStoreOperationsPaused) || selfCalls.Load() != beforeSelf+1 {
		t.Fatal("paused store claimed or read again")
	}
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET operations_enabled=true WHERE id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "pending" || mappingCalls.Load() != before || selfCalls.Load() != beforeSelf+1 {
		t.Fatalf("pause recovery bypassed shared cooldown: %s %v", got, err)
	}
	expireReadLease()
	// A fresh page exit spends zero attempts on a new mode record.
	cancelProbe, stopProbe = context.WithCancel(ctx)
	freshStop := stopProbe
	freshExit := func() { freshStop() }
	afterSelf.Store(&freshExit)
	if _, err := service.EnsureStoreMode(cancelProbe, owner1, store.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("fresh cancellation: %v", err)
	}
	restored, err = readStoreModeRecord(ctx, db, owner1, store.ID)
	if err != nil || restored.state != "" {
		t.Fatal("fresh cancellation spent an attempt")
	}
	expireReadLease()
	// Cipher rotation changes ciphertext without changing identity or scope.
	// Cleanup must be able to clear only its old lease, without requiring it.
	newCipher, err := service.cipher.Seal(accessToken, tokenAAD(owner1, sellerID, "access"))
	if err != nil {
		t.Fatal(err)
	}
	rotate := func() {
		if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET access_token_ciphertext=$2 WHERE id=$1::uuid", store.ID, newCipher); err != nil {
			t.Error("fixture rotation failed")
		}
	}
	afterSelf.Store(&rotate)
	beforeSelf, before = selfCalls.Load(), mappingCalls.Load()
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "pending" || selfCalls.Load() != beforeSelf+1 || mappingCalls.Load() != before {
		t.Fatalf("cipher drift dispatched mapping or stranded mode lease: %s %v", got, err)
	}
	restored, err = readStoreModeRecord(ctx, db, owner1, store.ID)
	if err != nil || restored.state != "" {
		t.Fatal("rotation did not clear exact reservation")
	}
	expireReadLease()
	// The same cleanup applies to mapping drift and revocation, without
	// allowing the old snapshot to send the second request or update a new scope.
	original, err := service.snapshot(ctx, owner1, store.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct{ sql, restore string }{
		{"UPDATE app.meli_store_connections SET marketplaces=jsonb_set(marketplaces,'{0,user_id}','789012'::jsonb) WHERE id=$1::uuid", "UPDATE app.meli_store_connections SET marketplaces=$2::jsonb WHERE id=$1::uuid"},
		{"UPDATE app.meli_store_connections SET status='reauth_required' WHERE id=$1::uuid", "UPDATE app.meli_store_connections SET status='connected',marketplaces=$2::jsonb WHERE id=$1::uuid"},
	} {
		drift := func() {
			if _, err := db.Exec(ctx, change.sql, store.ID); err != nil {
				t.Error("fixture drift failed")
			}
		}
		afterSelf.Store(&drift)
		beforeSelf, before = selfCalls.Load(), mappingCalls.Load()
		if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "pending" || selfCalls.Load() != beforeSelf+1 || mappingCalls.Load() != before {
			t.Fatalf("scope drift sent mapping: %s %v", got, err)
		}
		restored, err = readStoreModeRecord(ctx, db, owner1, store.ID)
		if err != nil || restored.state != "" {
			t.Fatal("scope drift did not clear exact reservation")
		}
		if _, err := db.Exec(ctx, change.restore, store.ID, string(original.marketsJSON)); err != nil {
			t.Fatal(err)
		}
		expireReadLease()
	}
	// A previous expired verifying lease is possible evidence of a prior
	// dispatch. Preserve its count and conservatively restore its retry tier.
	currentAuth, err := service.RequireStoreConnection(ctx, owner1, store.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldNeutralLease, err := claimStoreMode(ctx, db, owner1, store.ID, currentAuth, nil)
	if err != nil || oldNeutralLease == "" {
		t.Fatal("fixture previous claim missing")
	}
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_mode_checks SET lease_until=now()-interval '1 second' WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	cancelProbe, stopProbe = context.WithCancel(ctx)
	previousStop := stopProbe
	previousExit := func() { previousStop() }
	afterSelf.Store(&previousExit)
	if _, err := service.EnsureStoreMode(cancelProbe, owner1, store.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("expired predecessor cancellation: %v", err)
	}
	restored, err = readStoreModeRecord(ctx, db, owner1, store.ID)
	if err != nil || restored.state != "failed" || restored.attemptCount != 1 || restored.retryAt == nil || !restored.retryAt.After(time.Now().Add(4*time.Minute)) {
		t.Fatal("expired predecessor history lost")
	}
	if err := service.abandonStoreMode(ctx, owner1, store.ID, currentAuth, oldNeutralLease, storeModeRecord{}); !errors.Is(err, ErrCBTProbeStale) {
		t.Fatal("superseded predecessor cleanup altered row")
	}
	expireReadLease()
	// A bounded series of real synthetic failures persists its attempt budget.
	if _, err := db.Exec(ctx, "DELETE FROM app.meli_store_mode_checks WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	originalTimeout := service.client.Timeout
	before = mappingCalls.Load()
	for i, minutes := range []int{5, 15, 30, 60, 0} {
		// Actual 429/403 responses, bad JSON and client-side provider timeout
		// each spend one attempt; local cancellation above never does.
		modeFailure.Store([]int32{429, 403, 200, -1, 429}[i])
		if i == 3 {
			service.client.Timeout = 500 * time.Millisecond
		}
		want := "failed"
		if minutes == 0 {
			want = "paused"
		}
		if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != want {
			t.Fatalf("attempt %d: status=%s err=%v", i+1, got, err)
		}
		if i == 3 {
			service.client.Timeout = originalTimeout
		}
		var attempts int
		var seconds *float64
		if err := db.QueryRow(ctx, `SELECT attempt_count,extract(epoch FROM retry_at-clock_timestamp())::double precision
 FROM app.meli_store_mode_checks WHERE store_id=$1::uuid`, store.ID).Scan(&attempts, &seconds); err != nil || attempts != i+1 {
			t.Fatalf("persisted attempt %d: count=%d err=%v", i+1, attempts, err)
		}
		if minutes == 0 {
			if seconds != nil {
				t.Fatal("paused record has retry deadline")
			}
		} else {
			if seconds == nil || *seconds > float64(minutes*60) || *seconds < float64(minutes*60-5) {
				t.Fatalf("wrong backoff for attempt %d: %v", i+1, seconds)
			}
			if _, err := db.Exec(ctx, "UPDATE app.meli_store_mode_checks SET retry_at=now()-interval '1 second' WHERE store_id=$1::uuid", store.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "paused" || mappingCalls.Load() != before+5 {
		t.Fatalf("sixth attempt escaped persisted pause: %s %v", got, err)
	}
	// An actual new authorization, unlike a page refresh, resets the budget.
	modeFailure.Store(0)
	resetLink, err := service.Start(ctx, owner1)
	if err != nil {
		t.Fatal(err)
	}
	resetURL, err := urlParse(resetLink)
	if err != nil {
		t.Fatal(err)
	}
	challenge.Store(resetURL.Query().Get("code_challenge"))
	resetStore, err := service.Complete(ctx, resetURL.Query().Get("state"), "code_test", "")
	if err != nil || resetStore.ID != store.ID || resetStore.OperationModeStatus != "verified" {
		t.Fatalf("reauthorization did not reset paused state: %+v %v", resetStore, err)
	}
	var resetCount int
	if err := db.QueryRow(ctx, "SELECT attempt_count FROM app.meli_store_mode_checks WHERE store_id=$1::uuid", store.ID).Scan(&resetCount); err != nil || resetCount != 0 {
		t.Fatalf("successful grant did not reset attempt count: %d %v", resetCount, err)
	}
	// Two independently constructed services must share the same durable
	// per-store admission and fencing; no provider request under a live lease.
	if _, err := db.Exec(ctx, "DELETE FROM app.meli_store_mode_checks WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.snapshot(ctx, owner1, store.ID)
	if err != nil {
		t.Fatal(err)
	}
	authorized, err := service.accessFromSnapshot(owner1, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := claimStoreMode(ctx, db, owner1, store.ID, authorized, nil)
	if err != nil || lease == "" {
		t.Fatalf("durable lease missing: %v", err)
	}
	otherService, err := NewService(db, service.cfg)
	if err != nil {
		t.Fatal(err)
	}
	otherService.apiURL = mock.URL
	before = mappingCalls.Load()
	if got, err := otherService.EnsureStoreMode(ctx, owner1, strings.ToUpper(store.ID)); err != nil || got != "verifying" || mappingCalls.Load() != before {
		t.Fatalf("second service bypassed live lease: %s %v", got, err)
	}
	// An expired attempt can be recovered because all provider operations are GET.
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_mode_checks SET lease_until=now()-interval '1 second' WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := otherService.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "verified" || mappingCalls.Load() != before+1 {
		t.Fatalf("expired lease was not safely recovered: %s %v", got, err)
	}
	if err := service.finishStoreMode(ctx, owner1, store.ID, authorized, lease, *store.PublicationEvidence, nil); !errors.Is(err, ErrCBTProbeStale) {
		t.Fatalf("old attempt overwrote recovered evidence: %v", err)
	}
	if err := service.abandonStoreMode(ctx, owner1, store.ID, authorized, lease, storeModeRecord{}); !errors.Is(err, ErrCBTProbeStale) {
		t.Fatalf("old neutral cleanup overwrote recovered evidence: %v", err)
	}
	// Corrupted site coverage must not be treated as valid merely because
	// scope and version happen to match.
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_mode_checks SET sites='[]'::jsonb WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "verified" {
		t.Fatalf("invalid evidence could not be repaired: %s %v", got, err)
	}
	// Same number of sites but a different child ID invalidates the record.
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET marketplaces=jsonb_set(marketplaces,'{0,user_id}','789012'::jsonb) WHERE id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	changed, err := service.List(ctx, owner1)
	if err != nil || len(changed) != 1 || changed[0].OperationMode != "undetermined" || changed[0].OperationModeStatus != "pending" {
		t.Fatalf("same-count changed child retained evidence: %+v %v", changed, err)
	}
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "failed" {
		t.Fatalf("mismatching provider mapping was accepted: %s %v", got, err)
	}
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET marketplaces=$2::jsonb WHERE id=$1::uuid", store.ID, string(snapshot.marketsJSON)); err != nil {
		t.Fatal(err)
	}
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "verified" {
		t.Fatalf("restored exact mapping was not verified: %s %v", got, err)
	}
	// The automatic endpoint may not rotate an expired provider token.
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET access_token_expires_at=now()-interval '1 second' WHERE id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	before = mappingCalls.Load()
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "unavailable" || mappingCalls.Load() != before {
		t.Fatalf("automatic mode check used expired provider credentials: %s %v", got, err)
	}
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '3 hours' WHERE id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Complete(ctx, state, "code_test", ""); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("replayed state accepted: %v", err)
	}
	for mode, want := range map[string]string{"remote": "123456", "fulfillment": "345678"} {
		if _, got, err := service.RequireSiteConnection(ctx, owner1, store.ID, "MLM", mode); err != nil || got != want {
			t.Fatalf("MLM %s: got child %s, err %v; want %s", mode, got, err, want)
		}
	}
	for _, mode := range []string{"", "unknown"} {
		if _, _, err := service.RequireSiteConnection(ctx, owner1, store.ID, "MLM", mode); !errors.Is(err, ErrSiteNotAuthorized) {
			t.Fatalf("MLM %q must be rejected: %v", mode, err)
		}
	}

	var accessCipher, refreshCipher []byte
	if err := db.QueryRow(ctx, `SELECT access_token_ciphertext, refresh_token_ciphertext
 FROM app.meli_store_connections WHERE id=$1::uuid`, store.ID).Scan(&accessCipher, &refreshCipher); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(accessCipher), accessToken) || strings.Contains(string(refreshCipher), refreshToken) {
		t.Fatal("stored OAuth token was not encrypted")
	}
	if got, err := service.cipher.Open(refreshCipher, tokenAAD(owner1, sellerID, "refresh")); err != nil || got != refreshToken {
		t.Fatal("stored refresh token could not be decrypted for its owner")
	}
	if _, err := service.cipher.Open(refreshCipher, tokenAAD(owner2, sellerID, "refresh")); err == nil {
		t.Fatal("another owner's context decrypted the token")
	}

	// Hold common admission across two services and an actual reauthorization.
	// Only grant identity/mapping GETs may proceed; no parallel C0 suite.
	if _, err := db.Exec(ctx, "DELETE FROM app.meli_store_mode_checks WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	liveAuth, err := service.RequireStoreConnection(ctx, owner1, store.ID)
	if err != nil {
		t.Fatal(err)
	}
	readLease, err := service.claimCBTReadLease(ctx, owner1, store.ID, liveAuth, 30)
	if err != nil {
		t.Fatal(err)
	}
	before = autoTagCalls.Load()
	beforeSelf, beforeMapping := selfCalls.Load(), mappingCalls.Load()
	if got, err := otherService.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "pending" || selfCalls.Load() != beforeSelf || mappingCalls.Load() != beforeMapping {
		t.Fatalf("shared lease did not defer operating ensure: %s %v", got, err)
	}
	if _, err := otherService.ProbePublicationMode(ctx, owner1, store.ID); !errors.Is(err, ErrCBTProbeCooldown) {
		t.Fatalf("shared lease did not fence manual probe: %v", err)
	}
	busyLink, err := service.Start(ctx, owner1)
	if err != nil {
		t.Fatal(err)
	}
	busyURL, err := urlParse(busyLink)
	if err != nil {
		t.Fatal(err)
	}
	challenge.Store(busyURL.Query().Get("code_challenge"))
	busyStore, err := service.Complete(ctx, busyURL.Query().Get("state"), "code_test", "")
	if err != nil || busyStore.ID != store.ID || busyStore.Status != "connected" ||
		busyStore.PublicationEvidence != nil || autoTagCalls.Load() != before {
		t.Fatalf("grant must succeed without starting a parallel C0: %+v %v", busyStore, err)
	}
	beforeSelf, beforeMapping = selfCalls.Load(), mappingCalls.Load()
	if got, err := otherService.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "pending" || autoTagCalls.Load() != before || selfCalls.Load() != beforeSelf || mappingCalls.Load() != beforeMapping {
		t.Fatalf("reauthorization removed active common lease: %s %v", got, err)
	}
	// Expiry permits a replacement; a stale release may not delete it.
	if _, err := db.Exec(ctx, "UPDATE app.meli_cbt_read_leases SET lease_until=now()-interval '1 second' WHERE store_id=$1::uuid", store.ID); err != nil {
		t.Fatal(err)
	}
	freshAuth, err := service.RequireStoreConnection(ctx, owner1, store.ID)
	if err != nil {
		t.Fatal(err)
	}
	nextLease, err := otherService.claimCBTReadLease(ctx, owner1, store.ID, freshAuth, 60)
	if err != nil || nextLease == readLease {
		t.Fatalf("expired common lease not replaced: %v", err)
	}
	service.releaseCBTReadLease(ctx, owner1, store.ID, readLease)
	if _, err := service.claimCBTReadLease(ctx, owner1, store.ID, freshAuth, 30); !errors.Is(err, ErrCBTProbeCooldown) {
		t.Fatalf("stale release removed successor: %v", err)
	}
	otherService.releaseCBTReadLease(ctx, owner1, store.ID, nextLease)
	if got, err := service.EnsureStoreMode(ctx, owner1, store.ID); err != nil || got != "verified" {
		t.Fatalf("operating mode recovery after contention: %s %v", got, err)
	}
	independent, err := service.List(ctx, owner1)
	if err != nil || len(independent) != 1 || independent[0].PublicationEvidence != nil ||
		independent[0].OperationModeStatus != "verified" || independent[0].OperationModeCheckedAt == nil {
		t.Fatalf("automatic operating recovery changed publication evidence: %+v %v", independent, err)
	}
	// The restored manual publication path works without reauthorization.
	if _, err := service.ProbePublicationMode(ctx, owner1, store.ID); err != nil {
		t.Fatalf("independent publication recovery failed: %v", err)
	}
	recovered, err := service.List(ctx, owner1)
	if err != nil || len(recovered) != 1 || recovered[0].PublicationEvidence == nil ||
		recovered[0].OperationModeCheckedAt == nil || !recovered[0].OperationModeCheckedAt.Equal(*independent[0].OperationModeCheckedAt) {
		t.Fatalf("publication recovery altered operating evidence: %+v %v", recovered, err)
	}

	// An optional C0 failure after reauthorization must keep the new
	// grant connected, remove old evidence, and not retry on List.
	if name, err := service.UpdateDisplayName(ctx, owner1, store.ID, "  巴西主店  "); err != nil || name != "巴西主店" {
		t.Fatalf("pre-reauthorization alias: %q %v", name, err)
	}
	failAuto.Store(true)
	beforeReauth := autoTagCalls.Load()
	relink, err := service.Start(ctx, owner1)
	if err != nil {
		t.Fatal(err)
	}
	reurl, err := urlParse(relink)
	if err != nil {
		t.Fatal(err)
	}
	challenge.Store(reurl.Query().Get("code_challenge"))
	rebound, err := service.Complete(ctx, reurl.Query().Get("state"), "code_test", "")
	if err != nil || rebound.ID != store.ID || rebound.DisplayName != "巴西主店" || rebound.Status != "connected" || rebound.PublicationEvidence != nil || rebound.PublicationMode != "undetermined" {
		t.Fatalf("optional C0 failure changed authorization: %+v err=%v", rebound, err)
	}
	current, err := service.List(ctx, owner1)
	if err != nil || len(current) != 1 || current[0].PublicationEvidence != nil || autoTagCalls.Load() != beforeReauth+1 {
		t.Fatalf("failed C0 retained old evidence or retried on List: %+v err=%v calls=%d", current, err, autoTagCalls.Load())
	}

	if rebound.OperationMode != "mixed" || rebound.ListingMode != "up" ||
		current[0].OperationMode != "mixed" || current[0].ListingMode != "up" ||
		rebound.OperationModeStatus != "verified" || current[0].OperationModeStatus != "verified" {
		t.Fatal("optional C0 failure lost the independently persisted current operating evidence")
	}

	if _, err := service.UpdateDisplayName(ctx, owner2, store.ID, "other owner"); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("another owner changed the store display name: %v", err)
	}
	if _, err := service.UpdateDisplayName(ctx, owner1, store.ID, strings.Repeat("界", 33)); !errors.Is(err, ErrInvalidStoreDisplayName) {
		t.Fatalf("overlong store display name was accepted: %v", err)
	}
	if name, err := service.UpdateDisplayName(ctx, owner1, store.ID, "  巴西主店  "); err != nil || name != "巴西主店" {
		t.Fatalf("store display name normalization failed: name=%q err=%v", name, err)
	}
	current, err = service.List(ctx, owner1)
	if err != nil || len(current) != 1 || current[0].DisplayName != "巴西主店" || current[0].Nickname != "Synthetic CBT Seller" {
		t.Fatalf("custom display name was not persisted independently from official nickname: %+v err=%v", current, err)
	}
	if name, err := service.UpdateDisplayName(ctx, owner1, store.ID, strings.Repeat("界", 32)); err != nil || name != strings.Repeat("界", 32) {
		t.Fatalf("32-character boundary: %q %v", name, err)
	}
	if name, err := service.UpdateDisplayName(ctx, owner1, store.ID, "   "); err != nil || name != "" {
		t.Fatalf("empty display name should reset to official nickname: name=%q err=%v", name, err)
	}
	current, err = service.List(ctx, owner1)
	if err != nil || len(current) != 1 || current[0].DisplayName != "" || current[0].Nickname != "Synthetic CBT Seller" {
		t.Fatalf("reset was not persisted: %+v err=%v", current, err)
	}
	stores, err := service.List(ctx, owner2)
	if err != nil || len(stores) != 0 {
		t.Fatalf("another owner can see the store: %v, %v", stores, err)
	}
	if err := service.Disconnect(ctx, owner2, store.ID); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("another owner disconnected the store: %v", err)
	}
	other, err := service.Start(ctx, owner2)
	if err != nil {
		t.Fatal(err)
	}
	otherURL, err := urlParse(other)
	if err != nil {
		t.Fatal(err)
	}
	challenge.Store(otherURL.Query().Get("code_challenge"))
	if _, err := service.Complete(ctx, otherURL.Query().Get("state"), "code_test", ""); !errors.Is(err, ErrSellerOwned) {
		t.Fatalf("seller ownership transfer was not refused: %v", err)
	}
	for _, site := range []string{"", "MLM"} {
		sellerSite.Store(site)
		link, err := service.Start(ctx, owner2)
		if err != nil {
			t.Fatal(err)
		}
		u, err := urlParse(link)
		if err != nil {
			t.Fatal(err)
		}
		challenge.Store(u.Query().Get("code_challenge"))
		if _, err := service.Complete(ctx, u.Query().Get("state"), "code_test", ""); err == nil || err.Error() != "seller is not a CBT global account" {
			t.Fatalf("seller site %q must be rejected before binding: %v", site, err)
		}
	}

	if err := service.Disconnect(ctx, owner1, store.ID); err != nil {
		t.Fatal(err)
	}
	stores, err = service.List(ctx, owner1)
	if err != nil || len(stores) != 1 || stores[0].Status != "disconnected" {
		t.Fatalf("disconnect did not persist: %v, %v", stores, err)
	}
	if err := db.QueryRow(ctx, `SELECT access_token_ciphertext IS NULL AND refresh_token_ciphertext IS NULL
 FROM app.meli_store_connections WHERE id=$1::uuid`, store.ID).Scan(new(bool)); err != nil {
		t.Fatal(err)
	}
	sellerSite.Store("CBT")
	startGrant := func(owner string) func() (Store, error) {
		link, e := service.Start(ctx, owner)
		if e != nil {
			t.Fatal(e)
		}
		u, e := urlParse(link)
		if e != nil {
			t.Fatal(e)
		}
		return func() (Store, error) {
			challenge.Store(u.Query().Get("code_challenge"))
			return service.Complete(ctx, u.Query().Get("state"), "code_test", "")
		}
	}
	version := stores[0].UpdatedAt
	if e := service.Unbind(ctx, owner1, store.ID, version); !errors.Is(e, ErrStoreNotFound) {
		t.Fatalf("default gate: %v", e)
	}
	service.cfg.StoreUnbindEnabled = true
	if e := service.Unbind(ctx, owner2, store.ID, version); !errors.Is(e, ErrStoreNotFound) {
		t.Fatalf("foreign release: %v", e)
	}
	if e := service.Unbind(ctx, owner1, store.ID, version.Add(-time.Second)); !errors.Is(e, ErrBindingChanged) {
		t.Fatalf("stale release: %v", e)
	}
	seedPurchase := func(id string) {
		if _, e := db.Exec(ctx, `INSERT INTO app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,order_items)
 VALUES($1::uuid,'MLB','remote','987654','555','paid','USD',12.34,now(),now(),'[{"item_id":"MLB1","quantity":2}]')`, id); e != nil {
			t.Fatal(e)
		}
		if _, e := db.Exec(ctx, `INSERT INTO app.meli_order_purchases(store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny)
 VALUES($1,'MLB','remote','987654','555','12345678',39.99)`, id); e != nil {
			t.Fatal(e)
		}
	}
	checkPurchase := func(id string, want bool) {
		var found bool
		if e := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.meli_order_purchases WHERE store_id=$1 AND order_id='555' AND cost_cny=39.99)`, id).Scan(&found); e != nil || found != want {
			t.Fatalf("purchase present=%v, want %v: %v", found, want, e)
		}
	}
	// A configured allowlist is necessary but not sufficient. Both the
	// ordinary and exclusive transactions must refuse an archived UUID.
	policy, e := newCopyAccessPolicy(1, []copyAccessPair{{owner1, store.ID}})
	if e != nil {
		t.Fatal(e)
	}
	checkCopyStore := func(archived bool) {
		t.Helper()
		for _, exclusive := range []bool{false, true} {
			tx, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			err = policy.lockStoresMode(ctx, tx, owner1, []string{store.ID}, ErrCopyTaskNotFound, exclusive)
			_ = tx.Rollback(ctx)
			if (archived && !errors.Is(err, ErrCopyTaskNotFound)) || (!archived && err != nil) {
				t.Fatalf("copy membership archived=%v exclusive=%v: %v", archived, exclusive, err)
			}
		}
	}
	checkCopyStore(false) // Disconnected but not unbound: preserve existing semantics.
	seedPurchase(store.ID)
	scope := ListingScope{Site: "MLM", Logistic: "remote"}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
		VALUES ($1,$2,'remote','MLM777','{"id":"MLM777","seller_id":123456,"site_id":"MLM","title":"Old owner listing"}')`, store.ID, scope.Site); err != nil {
		t.Fatal(err)
	}
	var pendingAction string
	if err := db.QueryRow(ctx, `INSERT INTO app.meli_listing_actions
		(request_id,store_id,owner_user_id,parent_seller,seller,site_id,logistic_type,listing_id,up_id,input)
		VALUES (gen_random_uuid(),$1,$2,$3,'123456','MLM','remote','MLM777','U777','{"kind":"pictures"}')
		RETURNING request_id::text`, store.ID, owner1, store.SellerID).Scan(&pendingAction); err != nil {
		t.Fatal(err)
	}
	if err := service.Unbind(ctx, owner1, store.ID, version); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("unbind did not block an outstanding listing write: %v", err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM app.meli_listing_actions WHERE request_id=$1`, pendingAction); err != nil {
		t.Fatal(err)
	}
	lateGrant := startGrant(owner1)
	staleGrant := startGrant(owner1)
	if e := service.Unbind(ctx, owner1, store.ID, version); e != nil {
		t.Fatal(e)
	}
	checkCopyStore(true)
	if _, err := service.ListPublished(ctx, owner1, store.ID, scope, 0); err == nil {
		t.Fatal("archived listing was readable as current")
	}
	if _, e := staleGrant(); !errors.Is(e, ErrInvalidState) {
		t.Fatalf("old grant: %v", e)
	}
	if list, e := service.List(ctx, owner1); e != nil || len(list) != 0 {
		t.Fatalf("visible archive: %d %v", len(list), e)
	}
	service.cfg.StoreUnbindEnabled = false
	if _, e := startGrant(owner1)(); !errors.Is(e, ErrInvalidState) {
		t.Fatalf("disabled restoration: %v", e)
	}
	service.cfg.StoreUnbindEnabled = true
	reboundStore, e := startGrant(owner1)()
	if e != nil || reboundStore.ID != store.ID || reboundStore.OperationsEnabled || !reboundStore.ReadOnlyProtection {
		t.Fatalf("restore: %v", e)
	}
	if _, e := lateGrant(); !errors.Is(e, ErrInvalidState) {
		t.Fatalf("pre-release grant after recovery: %v", e)
	}
	checkPurchase(reboundStore.ID, true)
	if page, err := service.ListPublished(ctx, owner1, reboundStore.ID, scope, 0); err != nil || len(page.Items) != 1 {
		t.Fatalf("same owner did not recover listing snapshots: items=%d err=%v", len(page.Items), err)
	}
	if e := service.Unbind(ctx, owner1, store.ID, reboundStore.UpdatedAt); e != nil {
		t.Fatal(e)
	}
	var at time.Time
	if e := db.QueryRow(ctx, "SELECT unbound_at FROM app.meli_store_connections WHERE id=$1", store.ID).Scan(&at); e != nil {
		t.Fatal(e)
	}
	if ok, e := service.purgeStoreArchive(ctx, owner1, store.ID, at); ok || e != nil {
		t.Fatalf("early purge: %v", e)
	}
	newStore, e := startGrant(owner2)()
	if e != nil || newStore.ID == store.ID || newStore.DisplayName != "" {
		t.Fatalf("fresh binding: %v", e)
	}
	if _, e := startGrant(owner1)(); !errors.Is(e, ErrSellerOwned) {
		t.Fatalf("takeover: %v", e)
	}
	checkPurchase(newStore.ID, false)
	if page, err := service.ListPublished(ctx, owner2, newStore.ID, scope, 0); err != nil || len(page.Items) != 0 {
		t.Fatalf("new owner saw archived listing snapshots: items=%d err=%v", len(page.Items), err)
	}
	seedPurchase(newStore.ID)
	// Both owners now have history for this seller. After the second release,
	// an older state is stale globally, but a new grant may restore only its
	// own UUID, never the other owner's history or old operational flags.
	oldGrant := startGrant(owner1)
	if err := service.Unbind(ctx, owner2, newStore.ID, newStore.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := oldGrant(); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("callback predating another owner's release: %v", err)
	}
	checkRestore := func(owner, id string) Store {
		t.Helper()
		restored, err := startGrant(owner)()
		if err != nil || restored.ID != id || restored.OperationsEnabled || restored.MessagesEnabled ||
			restored.PublicationEnabled || !restored.ReadOnlyProtection || restored.Status != "connected" {
			t.Fatalf("archived owner restoration did not preserve identity and restrictions: %v", err)
		}
		return restored
	}
	firstAgain := checkRestore(owner1, store.ID)
	if foreign, err := service.List(ctx, owner2); err != nil || len(foreign) != 0 {
		t.Fatalf("foreign restoration exposed other owner's archive: %v", err)
	}
	if _, err := startGrant(owner2)(); !errors.Is(err, ErrSellerOwned) {
		t.Fatalf("historical owner displaced current owner: %v", err)
	}
	if err := service.Unbind(ctx, owner1, firstAgain.ID, firstAgain.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	checkRestore(owner2, newStore.ID)
	var expired time.Time
	if e := db.QueryRow(ctx, "UPDATE app.meli_store_connections SET unbound_at=now()-interval '721 hours' WHERE id=$1 RETURNING unbound_at", store.ID).Scan(&expired); e != nil {
		t.Fatal(e)
	}
	if ok, e := service.purgeStoreArchive(ctx, owner2, store.ID, expired); ok || e != nil {
		t.Fatalf("foreign purge: %v", e)
	}
	if ok, e := service.purgeStoreArchive(ctx, owner1, store.ID, at); ok || e != nil {
		t.Fatalf("stale purge: %v", e)
	}
	if ok, err := service.purgeStoreArchive(ctx, owner1, store.ID, expired); ok || err != nil {
		t.Fatalf("archive with listing history must be retained: purged=%v err=%v", ok, err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLM777'`, store.ID); err != nil {
		t.Fatal(err)
	}
	if ok, e := service.purgeStoreArchive(ctx, owner1, store.ID, expired); !ok || e != nil {
		t.Fatalf("expired purge: %v", e)
	}
	if list, e := service.List(ctx, owner2); e != nil || len(list) != 1 || list[0].ID != newStore.ID {
		t.Fatalf("new binding lost: %v", e)
	}
	checkPurchase(store.ID, false)
	checkPurchase(newStore.ID, true)
	_, _ = db.Exec(ctx, "DELETE FROM app.meli_store_connections WHERE id=$1", newStore.ID)
	// Clean only the synthetic fixtures belonging to this test.
	_, _ = db.Exec(ctx, "DELETE FROM app.meli_store_connections WHERE id=$1::uuid", store.ID)
	_, _ = db.Exec(ctx, "DELETE FROM app.meli_oauth_states WHERE owner_user_id IN ($1::uuid,$2::uuid)", owner1, owner2)
	_, _ = db.Exec(ctx, "DELETE FROM app.users WHERE id IN ($1::uuid,$2::uuid)", owner1, owner2)
}

func TestInvalidStoreID(t *testing.T) {
	if validUUID("bad-store-id") || !validUUID("550e8400-e29b-41d4-a716-446655440000") {
		t.Fatal("unexpected store UUID validation")
	}
}

func urlParse(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	return u, nil
}
