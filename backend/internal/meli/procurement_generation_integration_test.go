package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func requireProcurementGenerationFixture(t *testing.T) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PG17")
	}
	config, e := pgxpool.ParseConfig(dsn)
	if e != nil || !strings.HasSuffix(config.ConnConfig.Database, "_test") || (config.ConnConfig.Host != "127.0.0.1" && config.ConnConfig.Host != "localhost") {
		t.Fatal("requires loopback disposable _test database")
	}
}

func TestProcurementGenerationRealCorePathsPG17(t *testing.T) {
	requireProcurementGenerationFixture(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	var version int
	must(db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version))
	if version/10000 != 17 {
		t.Fatalf("expected PG17, got %d", version)
	}
	var parent string
	must(db.QueryRow(ctx, "SELECT seller_id FROM app.meli_store_connections WHERE id=$1", store).Scan(&parent))
	gen := func() string {
		t.Helper()
		var g string
		must(db.QueryRow(ctx, "SELECT procurement_generation::text FROM app.meli_store_connections WHERE id=$1", store).Scan(&g))
		if !validUUID(g) {
			t.Fatal("invalid generation")
		}
		return g
	}
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	permit := func() procurementStorePermit {
		t.Helper()
		p, e := readProcurementStorePermit(ctx, db, owner, store, scope)
		must(e)
		if p.child != "987654" || p.parent != parent {
			t.Fatal("wrong store scope")
		}
		return p
	}
	deny := func() {
		t.Helper()
		if p, e := readProcurementStorePermit(ctx, db, owner, store, scope); e == nil || p != (procurementStorePermit{}) {
			t.Fatalf("unauthorized read %v", e)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(ctx, q, args...); must(e) }
	must(s.CheckProcurementGenerationSchema(ctx))
	// A legitimately missing trigger must be diagnosed before OAuth starts.
	for _, bad := range []string{
		"ALTER TABLE app.meli_store_connections DISABLE TRIGGER rotate_procurement_generation",
		"DROP TRIGGER rotate_procurement_generation ON app.meli_store_connections; CREATE TRIGGER rotate_procurement_generation BEFORE INSERT OR UPDATE ON app.meli_store_connections FOR EACH ROW WHEN (false) EXECUTE FUNCTION app.rotate_procurement_generation()",
		"ALTER TABLE app.meli_store_connections DROP CONSTRAINT procurement_generation_nonzero; ALTER TABLE app.meli_store_connections ADD CONSTRAINT procurement_generation_nonzero CHECK (true)",
	} {
		tx, e := db.Begin(ctx)
		must(e)
		defer tx.Rollback(ctx)
		if _, e = tx.Exec(ctx, bad); e != nil {
			t.Fatal(e)
		}
		if e = checkProcurementGenerationSchema(ctx, tx); !errors.Is(e, errProcurementGenerationSchema) {
			t.Fatalf("invalid schema passed preflight: %v", e)
		}
		must(tx.Rollback(ctx))
	}
	var e error

	// Start from a usable token and retain the generation across the actual
	// refresh path, while changing the exact token checkpoint.
	exec(`UPDATE app.meli_store_connections SET access_token_expires_at=clock_timestamp()+interval '1 hour' WHERE id=$1`, store)
	first := permit()
	var hold, invalid atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	finishHold := func() { once.Do(func() { close(release) }) }
	defer finishHold()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			if r.Method != http.MethodPost || r.ParseForm() != nil {
				http.Error(w, "synthetic bad token request", 400)
				return
			}
			switch r.Form.Get("grant_type") {
			case "refresh_token":
				if invalid.Load() {
					w.WriteHeader(400)
					fmt.Fprint(w, `{"error":"invalid_grant"}`)
					return
				}
				if hold.Load() {
					close(entered)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				fmt.Fprint(w, `{"access_token":"new-synthetic-access","refresh_token":"new-synthetic-refresh","expires_in":10800}`)
			case "authorization_code":
				fmt.Fprint(w, `{"access_token":"new-grant-synthetic-access","refresh_token":"new-grant-synthetic-refresh","expires_in":10800}`)
			default:
				http.Error(w, "synthetic unexpected grant", 400)
			}
		case "/users/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": json.Number(parent), "nickname": "synthetic", "site_id": "CBT", "status": map[string]any{"sell": map[string]bool{"allow": true}}})
		case "/users/" + parent:
			fmt.Fprint(w, `{"tags":["user_product_seller"]}`)
		case "/marketplace/users/" + parent:
			_ = json.NewEncoder(w).Encode(map[string]any{"user_id": json.Number(parent), "site_id": "CBT", "marketplaces": []map[string]any{{"user_id": 987654, "site_id": "MLB", "logistic_type": "remote", "business_model": "CBT CN International Drop Shipping", "user_product": true}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer func() { finishHold(); mock.Close() }()
	s.apiURL = mock.URL
	must(s.ForceRefresh(ctx, owner, store))
	renewed := permit()
	if renewed.generation != first.generation || renewed.accessStamp == first.accessStamp || renewed.refreshStamp == first.refreshStamp {
		t.Fatal("ordinary refresh invalidated binding or reused token checkpoint")
	}
	if e = verifyProcurementStorePermit(ctx, db, first); !errors.Is(e, ErrBindingChanged) {
		t.Fatalf("in-flight old token accepted: %v", e)
	}
	must(verifyProcurementStorePermit(ctx, db, renewed))
	// Independently scoped controls do not rotate this read authorization.
	for _, setting := range []string{"messages", "publication"} {
		_, e = s.SetStoreOperationPreference(ctx, owner, store, setting, false)
		must(e)
		_, e = s.SetStoreOperationPreference(ctx, owner, store, setting, true)
		must(e)
	}
	_, e = s.SetStoreOperationPreference(ctx, owner, store, "read_only", true)
	must(e)
	if permit() != renewed {
		t.Fatal("independent or read-only preference invalidated a permitted read")
	}
	exec(`UPDATE app.meli_store_connections SET display_name='Synthetic name',publication_rules='{}',publication_rules_revision=publication_rules_revision+1 WHERE id=$1`, store)
	if permit() != renewed {
		t.Fatal("metadata changed read permit")
	}
	_, e = s.SetStoreOperationPreference(ctx, owner, store, "operations", false)
	must(e)
	paused := gen()
	deny()
	_, e = s.SetStoreOperationPreference(ctx, owner, store, "operations", true)
	must(e)
	if resumed := permit(); resumed.generation == paused || resumed.generation == renewed.generation {
		t.Fatal("operations ABA revived old mapping")
	}

	startGrant := func(who string) string {
		t.Helper()
		link, e := s.Start(ctx, who)
		must(e)
		u, e := url.Parse(link)
		must(e)
		return u.Query().Get("state")
	}
	grant := func(state string) (Store, error) { return s.Complete(ctx, state, "synthetic-code", "") }
	// OAuth and an in-flight refresh contend on the same real DB row; the
	// older refresh must not overwrite a successful fresh grant.
	hold.Store(true)
	before := permit()
	done := make(chan error, 1)
	go func() { done <- s.ForceRefresh(ctx, owner, store) }()
	select {
	case <-entered:
	case e := <-done:
		t.Fatalf("refresh never entered %v", e)
	case <-ctx.Done():
		t.Fatal("refresh timed out")
	}
	deny()
	if gen() != before.generation {
		t.Fatal("refresh claim rotated a binding")
	}
	rebound, e := grant(startGrant(owner))
	must(e)
	after := permit()
	if rebound.ID != store || after.generation == before.generation {
		t.Fatal("same-seller OAuth did not rotate")
	}
	finishHold()
	hold.Store(false)
	if e = <-done; !errors.Is(e, ErrRefreshUnknown) {
		t.Fatalf("stale refresh overwrote new grant: %v", e)
	}
	if permit() != after {
		t.Fatal("late refresh changed new authorization")
	}
	var other string
	must(db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&other))
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_, _ = db.Exec(cleanup, "DELETE FROM app.meli_oauth_states WHERE owner_user_id=$1", other)
		_, _ = db.Exec(cleanup, "DELETE FROM app.users WHERE id=$1", other)
	})
	if _, e = grant(startGrant(other)); !errors.Is(e, ErrSellerOwned) {
		t.Fatalf("cross owner grant %v", e)
	}
	if permit() != after {
		t.Fatal("rejected owner changed generation")
	}

	invalid.Store(true)
	badBefore := gen()
	if e = s.ForceRefresh(ctx, owner, store); !errors.Is(e, ErrReauthorizationRequired) {
		t.Fatalf("expected invalid grant %v", e)
	}
	deny()
	if gen() == badBefore {
		t.Fatal("invalid grant did not rotate")
	}
	invalid.Store(false)
	restored, e := grant(startGrant(owner))
	must(e)
	if restored.ID != store {
		t.Fatal("reauthorization changed UUID")
	}
	live := permit()
	must(s.Disconnect(ctx, owner, store))
	deny()
	if gen() == live.generation {
		t.Fatal("disconnect did not rotate")
	}
	newGrant, e := grant(startGrant(owner))
	must(e)
	if newGrant.ID != store || permit().generation == live.generation {
		t.Fatal("same seller reconnect revived generation")
	}
	// Actual archive/restore preserves old UUID only, never old epoch or policy.
	s.cfg.StoreUnbindEnabled = true
	stale := startGrant(owner)
	must(s.Unbind(ctx, owner, store, newGrant.UpdatedAt))
	archived := gen()
	deny()
	if _, e = grant(stale); !errors.Is(e, ErrInvalidState) {
		t.Fatalf("stale pre-unbind callback %v", e)
	}
	if gen() != archived {
		t.Fatal("rejected callback changed archive")
	}
	fresh, e := grant(startGrant(owner))
	must(e)
	if fresh.ID != store || fresh.OperationsEnabled || !fresh.ReadOnlyProtection || gen() == archived {
		t.Fatal("archive restore changed UUID or revived permissions/generation")
	}
	deny()
	_, e = s.SetStoreOperationPreference(ctx, owner, store, "operations", true)
	must(e)
	_ = permit()
}

// Database-side defense against unknown/old writers and malformed verified
// mappings. These raw statements are synthetic fault fixtures only.
func TestProcurementGenerationConservativeTransitionPG17(t *testing.T) {
	requireProcurementGenerationFixture(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx := context.Background()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(ctx, q, args...); must(e) }
	gen := func() string {
		t.Helper()
		var g string
		must(db.QueryRow(ctx, "SELECT procurement_generation::text FROM app.meli_store_connections WHERE id=$1", store).Scan(&g))
		return g
	}
	verifyRotate := func(q string, args ...any) {
		t.Helper()
		g := gen()
		exec(q, args...)
		if gen() == g {
			t.Fatal("unexpected generation preservation")
		}
	}
	must(s.CheckProcurementGenerationSchema(ctx))
	verifyRotate(`UPDATE app.meli_store_connections SET access_token_expires_at=clock_timestamp()+interval '1 hour' WHERE id=$1`, store)
	verifyRotate(`UPDATE app.meli_store_connections SET procurement_generation=NULL WHERE id=$1`, store)
	old := gen()
	verifyRotate(`UPDATE app.meli_store_connections SET procurement_generation=gen_random_uuid() WHERE id=$1`, store)
	verifyRotate(`UPDATE app.meli_store_connections SET procurement_generation=$2::uuid WHERE id=$1`, store, old)
	if gen() == old {
		t.Fatal("caller restored stale epoch")
	}
	var originalSeller, otherOwner string
	must(db.QueryRow(ctx, "SELECT seller_id FROM app.meli_store_connections WHERE id=$1", store).Scan(&originalSeller))
	must(db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&otherOwner))
	t.Cleanup(func() {
		done, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_, _ = db.Exec(done, "DELETE FROM app.meli_store_connections WHERE id=$1 AND owner_user_id=$2", store, otherOwner)
		_, _ = db.Exec(done, "DELETE FROM app.users WHERE id=$1", otherOwner)
	})
	verifyRotate(`UPDATE app.meli_store_connections SET seller_id='99999999' WHERE id=$1`, store)
	verifyRotate(`UPDATE app.meli_store_connections SET seller_id=$2 WHERE id=$1`, store, originalSeller)
	verifyRotate(`UPDATE app.meli_store_connections SET owner_user_id=$2 WHERE id=$1`, store, otherOwner)
	verifyRotate(`UPDATE app.meli_store_connections SET owner_user_id=$2 WHERE id=$1`, store, owner)
	for _, caseName := range []string{"old_writer", "expired_lease", "partial_cipher", "no_clear", "ambiguous_map"} {
		exec(`UPDATE app.meli_store_connections SET refresh_lock=gen_random_uuid(),refresh_lease_until=clock_timestamp()+interval '30 seconds' WHERE id=$1`, store)
		if caseName == "expired_lease" {
			exec(`UPDATE app.meli_store_connections SET refresh_lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, store)
		}
		if caseName == "ambiguous_map" {
			exec(`UPDATE app.meli_store_connections SET marketplaces=marketplaces||marketplaces WHERE id=$1`, store)
		}
		switch caseName {
		case "old_writer":
			verifyRotate(`UPDATE app.meli_store_connections SET access_token_ciphertext='\x11',refresh_token_ciphertext='\x22',access_token_expires_at=clock_timestamp()+interval '1 hour',refresh_lock=NULL,refresh_lease_until=NULL WHERE id=$1`, store)
		case "partial_cipher":
			verifyRotate(`UPDATE app.meli_store_connections SET access_token_ciphertext='\x33',refresh_lock=NULL,refresh_lease_until=NULL,procurement_generation=NULL WHERE id=$1`, store)
		case "no_clear":
			verifyRotate(`UPDATE app.meli_store_connections SET access_token_ciphertext='\x44',refresh_token_ciphertext='\x55',procurement_generation=NULL WHERE id=$1`, store)
			exec(`UPDATE app.meli_store_connections SET refresh_lock=NULL,refresh_lease_until=NULL WHERE id=$1`, store)
		default:
			verifyRotate(`UPDATE app.meli_store_connections SET access_token_ciphertext='\x66',refresh_token_ciphertext='\x77',access_token_expires_at=clock_timestamp()+interval '1 hour',refresh_lock=NULL,refresh_lease_until=NULL,procurement_generation=NULL WHERE id=$1`, store)
		}
	}
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	if _, e := readProcurementStorePermit(ctx, db, owner, store, scope); !errors.Is(e, ErrSiteNotAuthorized) {
		t.Fatalf("malformed verified map admitted %v", e)
	}
	verifyRotate(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987654,"site_id":"MLM","logistic_type":"remote"}]' WHERE id=$1`, store)
	if _, e := readProcurementStorePermit(ctx, db, owner, store, scope); !errors.Is(e, ErrSiteNotAuthorized) {
		t.Fatalf("cross-site child admitted %v", e)
	}
	verifyRotate(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]' WHERE id=$1`, store)
	if _, e := readProcurementStorePermit(ctx, db, owner, store, scope); e != nil {
		t.Fatal(e)
	}
	// A malformed orphan lease and its disappearance are not a normal claim.
	verifyRotate(`UPDATE app.meli_store_connections SET refresh_lease_until=clock_timestamp()+interval '30 seconds' WHERE id=$1`, store)
	verifyRotate(`UPDATE app.meli_store_connections SET refresh_lease_until=NULL WHERE id=$1`, store)
	// Acquiring an ordinary lease does not rotate but fully blocks read permits.
	g := gen()
	exec(`UPDATE app.meli_store_connections SET refresh_lock=gen_random_uuid(),refresh_lease_until=clock_timestamp()+interval '30 seconds' WHERE id=$1`, store)
	if gen() != g {
		t.Fatal("ordinary lease acquisition rotated")
	}
	if _, e := readProcurementStorePermit(ctx, db, owner, store, scope); !errors.Is(e, ErrSiteNotAuthorized) {
		t.Fatalf("active refresh admitted %v", e)
	}
	verifyRotate(`UPDATE app.meli_store_connections SET refresh_lock=NULL,refresh_lease_until=NULL WHERE id=$1`, store)
}
