package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The hosted runner stops and starts its disposable PG17 container between
// phases. Keep only a fixture digest and postmaster start time on the runner.
func TestWB06CopyPostgresRestart(t *testing.T) {
	phase := os.Getenv("TEST_RESTART_PHASE")
	if phase == "" {
		t.Skip("requires real PostgreSQL restart")
	}
	if phase != "before" && phase != "down" && phase != "after" {
		t.Fatal("invalid restart phase")
	}
	dsn, evidence := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_WB06_RESTART_EVIDENCE")
	if dsn == "" || evidence == "" {
		t.Fatal("disposable restart database and evidence path required")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Port != 5432 || cfg.ConnConfig.Database != "una_seller_test" {
		t.Fatal("restart test requires dedicated CI loopback database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if phase == "down" {
		if _, err := os.ReadFile(evidence); err != nil {
			t.Fatal("missing before-phase evidence")
		}
		offline, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		if err := db.Ping(offline); err == nil {
			t.Fatal("PostgreSQL still reachable during stopped phase")
		}
		t.Log("PASS: WB-06C PostgreSQL unavailable during real stop")
		return
	}

	const owner = "3b1c0000-0000-4000-8000-0000000000e1"
	const store = "3b1c0000-0000-4000-8000-0000000000e2"
	const merchant = "900889"
	const firstRequest = "3b1c0000-0000-4000-8000-0000000000e3"
	const retryRequest = "3b1c0000-0000-4000-8000-0000000000e4"
	const otherOwner = "3b1c0000-0000-4000-8000-0000000000e5"
	clean := func() {
		for _, q := range []string{
			"DELETE FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.own_products WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.meli_store_connections WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.users WHERE id=$1::uuid",
		} {
			if _, err := db.Exec(ctx, q, owner); err != nil {
				t.Errorf("copy restart fixture cleanup failed: %v", err)
			}
		}
	}
	service, err := NewService(db, Config{
		ClientID: "synthetic_app", ClientSecret: "synthetic_secret",
		RedirectURI:        "https://example.invalid" + CallbackPath,
		TokenEncryptionKey: base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901")),
		CopyTasksEnabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls, descriptions atomic.Int32
	var limit atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected fixture request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/marketplace/items/MLB1":
			fmt.Fprint(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT1","title":"Restart copy","permalink":"https://produto.mercadolivre.com.br/MLB1"}`)
		case "/marketplace/items/CBT1":
			fmt.Fprintf(w, `{"id":"CBT1","site_id":"CBT","seller_id":%s,"category_id":"CBT123","variations":[],"pictures":[{"id":"one","secure_url":"https://http2.mlstatic.com/image.jpg"}]}`, merchant)
		case "/marketplace/items/CBT1/migration_live_listing":
			fmt.Fprint(w, `{"item_id":"CBT1","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`)
		case "/items/CBT1/marketplace_items":
			if limit.Load() {
				w.Header().Set("Retry-After", "600")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			fmt.Fprint(w, `{"item_id":"CBT1","marketplace_items":[{"item_id":"MLB1","site_id":"MLB"}]}`)
		case "/marketplace/items/CBT1/description":
			descriptions.Add(1)
			fmt.Fprint(w, `{"plain_text":"Restart description"}`)
		default:
			t.Errorf("unexpected fixture path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	service.apiURL, service.client = server.URL, server.Client()
	service.importSourceRequests.interval = time.Nanosecond
	input := CopyTaskInput{RequestID: firstRequest, StoreID: store, Site: "MLB", Logistic: "remote", ItemID: "MLB1"}
	var started time.Time
	if err := db.QueryRow(ctx, "SELECT pg_postmaster_start_time()").Scan(&started); err != nil {
		t.Fatal(err)
	}
	type proof struct {
		Started time.Time
		Digest  [32]byte
	}
	snapshot := func() proof {
		t.Helper()
		var raw []byte
		if err := db.QueryRow(ctx, `SELECT jsonb_build_object(
 'tasks',(SELECT jsonb_agg(to_jsonb(t) ORDER BY t.id) FROM app.meli_copy_tasks t WHERE t.owner_user_id=$1::uuid),
 'products',(SELECT jsonb_agg(to_jsonb(p) ORDER BY p.id) FROM app.own_products p WHERE p.owner_user_id=$1::uuid),
 'refs',(SELECT jsonb_agg(to_jsonb(r) ORDER BY r.own_product_id,r.variant_key,r.position) FROM app.media_refs r WHERE r.owner_user_id=$1::uuid))`, owner).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return proof{Started: started, Digest: sha256.Sum256(raw)}
	}

	if phase == "before" {
		if err := migrations.Apply(ctx, db); err != nil {
			t.Fatal(err)
		}
		clean()
		access, err := service.cipher.Seal("synthetic_old_access", tokenAAD(owner, merchant, "access"))
		if err != nil {
			t.Fatal(err)
		}
		refresh, err := service.cipher.Seal("synthetic_old_refresh", tokenAAD(owner, merchant, "refresh"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, "INSERT INTO app.users(id) VALUES($1::uuid)", owner); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO app.meli_store_connections
 (id,owner_user_id,seller_id,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
 VALUES($1::uuid,$2::uuid,$3,$4,$5,now()+interval '1 hour','[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]','verified')`,
			store, owner, merchant, access, refresh); err != nil {
			t.Fatal(err)
		}
		first, err := service.StartCopyTask(ctx, owner, input)
		if err != nil {
			t.Fatal(err)
		}
		if worked, err := service.runCopyTaskStep(ctx); !worked || err != nil {
			t.Fatalf("first task: %t %v", worked, err)
		}
		out, err := service.GetCopyTask(ctx, owner, first.ID)
		if err != nil || out.State != "completed" || out.ProductID == nil || out.PendingImages != 1 || !out.PublicationBlocked {
			t.Fatalf("invalid completed fixture: %+v %v", out, err)
		}
		input.RequestID = retryRequest
		second, err := service.StartCopyTask(ctx, owner, input)
		if err != nil {
			t.Fatal(err)
		}
		limit.Store(true)
		var remote ListingPlatformError
		if worked, err := service.runCopyTaskStep(ctx); !worked || !errors.As(err, &remote) || int(remote) != 429 {
			t.Fatalf("expected real mock HTTP 429: %t %v", worked, err)
		}
		var checkpoint []byte
		var deferred bool
		if err := db.QueryRow(ctx, `SELECT checkpoint,state='retry_wait' AND error_code='rate_limited' AND next_due_at>clock_timestamp()
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, second.ID).Scan(&checkpoint, &deferred); err != nil || !deferred {
			t.Fatalf("429 checkpoint not saved: %v", err)
		}
		var cp importSelectedCheckpoint
		if err := json.Unmarshal(checkpoint, &cp); err != nil || len(cp.Reads) != 3 || !cp.RetryUntil.After(time.Now()) {
			t.Fatal("invalid persisted read checkpoint")
		}
		// Deliberately seed an in-flight crash lease while preserving the
		// checkpoint's real 429 deadline. No simulated PostgreSQL restart.
		if _, err := db.Exec(ctx, "UPDATE app.meli_copy_tasks SET next_due_at=clock_timestamp()-interval '1 second' WHERE id=$1::uuid", second.ID); err != nil {
			t.Fatal(err)
		}
		held, err := service.claimCopyTask(ctx)
		if err != nil || held.ID != second.ID || !bytes.Equal(held.Checkpoint, checkpoint) {
			t.Fatalf("claim fixture: %v", err)
		}
		if _, err := db.Exec(ctx, "UPDATE app.meli_copy_tasks SET lease_until=clock_timestamp()+interval '10 minutes' WHERE id=$1::uuid", second.ID); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(snapshot())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(evidence, raw, 0600); err != nil {
			t.Fatal(err)
		}
		t.Log("PASS: completed product/pending refs and 429 checkpoint/held lease committed before stop")
		return
	}

	defer clean()
	defer os.Remove(evidence)
	raw, err := os.ReadFile(evidence)
	if err != nil {
		t.Fatal(err)
	}
	var before proof
	if err := json.Unmarshal(raw, &before); err != nil {
		t.Fatal(err)
	}
	after := snapshot()
	if !after.Started.After(before.Started) || after.Digest != before.Digest {
		t.Fatal("postmaster start time did not advance or durable fixture changed across restart")
	}
	t.Log("PASS: new PostgreSQL postmaster, exact task/product/ref snapshot preserved")
	first, err := service.StartCopyTask(ctx, owner, input)
	if err != nil || first.State != "completed" || first.ProductID == nil || first.PendingImages != 1 || !first.PublicationBlocked {
		t.Fatalf("completed request replay after restart: %+v %v", first, err)
	}
	var stale copyTask
	if err := db.QueryRow(ctx, `SELECT id::text,owner_user_id::text,store_id::text,merchant_id,child_seller_id,item_id,lease_token::text,
 site_id,logistic_type,checkpoint,failures FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND request_id=$2::uuid`, owner, retryRequest).
		Scan(&stale.ID, &stale.Owner, &stale.Store, &stale.Merchant, &stale.Child, &stale.Item, &stale.Lease, &stale.Scope.Site, &stale.Scope.Logistic, &stale.Checkpoint, &stale.Failures); err != nil {
		t.Fatal(err)
	}
	if _, err := service.GetCopyTask(ctx, otherOwner, stale.ID); !errors.Is(err, ErrCopyTaskNotFound) {
		t.Fatal("cross-owner restart lookup not rejected")
	}
	if _, err := service.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("live lease duplicated after restart: %v", err)
	}
	if _, err := db.Exec(ctx, "UPDATE app.meli_copy_tasks SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1::uuid", stale.ID); err != nil {
		t.Fatal(err)
	}
	// Reclaim once, but restored 429 cooldown must still prevent any HTTP.
	var remote ListingPlatformError
	if worked, err := service.runCopyTaskStep(ctx); !worked || !errors.As(err, &remote) || int(remote) != 429 || calls.Load() != 0 {
		t.Fatalf("restart ignored saved cooldown: %t %v calls=%d", worked, err, calls.Load())
	}
	var checkpoint []byte
	var retryWait bool
	if err := db.QueryRow(ctx, `SELECT checkpoint,state='retry_wait' AND lease_token IS NULL AND next_due_at>clock_timestamp()
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, stale.ID).Scan(&checkpoint, &retryWait); err != nil || !retryWait || !bytes.Equal(checkpoint, stale.Checkpoint) {
		t.Fatal("reclaimed cooldown or checkpoint was not preserved")
	}
	row, _, err := service.listingScope(ctx, owner, store, stale.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.finishCopyStep(ctx, stale, row, checkpoint, context.Canceled); !errors.Is(err, errCopyLeaseLost) {
		t.Fatalf("pre-restart lease mutated task: %v", err)
	}
	t.Log("PASS: live lease exclusion, expiry reclaim, stale lease fencing and persisted 429 cooldown")
	// Advance only the synthetic task's deadline, not the database clock.
	var cp importSelectedCheckpoint
	if err := json.Unmarshal(checkpoint, &cp); err != nil {
		t.Fatal(err)
	}
	cp.RetryUntil = time.Now().Add(-time.Second)
	checkpoint, err = cp.encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE app.meli_copy_tasks SET checkpoint=$2,next_due_at=clock_timestamp()-interval '1 second' WHERE id=$1::uuid", stale.ID, checkpoint); err != nil {
		t.Fatal(err)
	}
	if worked, err := service.runCopyTaskStep(ctx); !worked || err != nil {
		t.Fatalf("resume after restart: %t %v", worked, err)
	}
	input.RequestID = retryRequest
	second, err := service.StartCopyTask(ctx, owner, input)
	if err != nil || second.ID != stale.ID || second.State != "completed" || second.ProductID == nil || *second.ProductID == *first.ProductID || second.PendingImages != 1 || !second.PublicationBlocked {
		t.Fatalf("invalid recovered task: %+v %v", second, err)
	}
	var tasks, products, refs, identities int
	if err := db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND state='completed' AND checkpoint IS NULL AND publication_blocked),
 (SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid),
 (SELECT count(*) FROM app.media_refs WHERE owner_user_id=$1::uuid AND state='pending' AND asset_id IS NULL),
 (SELECT count(*) FROM app.meli_import_identities WHERE owner_user_id=$1::uuid)`, owner).Scan(&tasks, &products, &refs, &identities); err != nil ||
		tasks != 2 || products != 2 || refs != 2 || identities != 0 || descriptions.Load() != 1 {
		t.Fatalf("unexpected restored result: tasks=%d products=%d refs=%d identities=%d descriptions=%d err=%v", tasks, products, refs, identities, descriptions.Load(), err)
	}
	if _, err := service.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("completed tasks reclaimed: %v", err)
	}
	t.Log("PASS: resumed source read, exactly one product per request, pending refs and publication block preserved")
}
