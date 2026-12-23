package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
)

// Shared by the ordinary PostgreSQL and real disposable S3 acceptance tests.
// All synthetic rows are in the caller's rollback-only test transaction.
func seedCopyImageProduct(t *testing.T, ctx context.Context, tx pgx.Tx, owner string) string {
	t.Helper()
	var product string
	if err := tx.QueryRow(ctx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($1::uuid,'mercadolibre','MLB','https://example.invalid/product','source','copy image fixture') RETURNING id::text`, owner).Scan(&product); err != nil {
		t.Fatal(err)
	}
	// The worker now checks the actual store's persisted operation setting.
	var store, merchant string
	if err := tx.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status)
 VALUES($1::uuid,(10000000000000000000::numeric+abs(hashtextextended(gen_random_uuid()::text,0)::numeric))::text,'disconnected') RETURNING id::text,seller_id`, owner).Scan(&store, &merchant); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,state,product_id,finished_at)
 VALUES ($1::uuid,gen_random_uuid(),$3::uuid,$4,'456','MLB','remote','MLB123','completed',$2::uuid,clock_timestamp())`, owner, product, store, merchant); err != nil {
		t.Fatal(err)
	}
	return product
}

func seedCopyImageRef(t *testing.T, ctx context.Context, tx pgx.Tx, owner, product string, position int) {
	t.Helper()
	if _, err := tx.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,position,source_url)
 VALUES ($1::uuid,$2::uuid,$3,$4)`, owner, product, position, fmt.Sprintf("https://http2.mlstatic.com/image-%d.jpg", position)); err != nil {
		t.Fatal(err)
	}
}

func TestCopyImageWorkerPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal("repeat migration:", err)
	}
	tx, err := store.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	const owner = "2a9c0000-0000-4000-8000-000000000093"
	if _, err := tx.Exec(ctx, "INSERT INTO app.users(id) VALUES ($1::uuid)", owner); err != nil {
		t.Fatal(err)
	}
	product := seedCopyImageProduct(t, ctx, tx, owner)
	data := testStorePNG(t)
	objects := &assetTestObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{}}}
	w := &CopyImageWorker{db: tx, assets: newAssetService(tx, "test-copy-worker", objects)}
	if err := w.CheckSchema(ctx); err != nil {
		t.Fatal(err)
	}
	calls := 0
	w.download = func(context.Context, string) ([]byte, error) {
		calls++
		return data, nil
	}
	step := func() {
		t.Helper()
		if worked, err := w.step(ctx); err != nil || !worked {
			t.Fatalf("worker step: %t %v", worked, err)
		}
	}
	check := func(position int, wantState, wantCode string, wantAttempts int) *string {
		t.Helper()
		var state, code string
		var attempts int
		var released bool
		var asset *string
		err := tx.QueryRow(ctx, `SELECT state,copy_error_code,copy_attempts,copy_lease_token IS NULL AND copy_lease_until IS NULL,asset_id::text
 FROM app.media_refs WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND position=$3`, owner, product, position).Scan(&state, &code, &attempts, &released, &asset)
		if err != nil || state != wantState || code != wantCode || attempts != wantAttempts || !released || (state == "ready") != (asset != nil) {
			t.Fatalf("slot %d: %s %s attempts=%d released=%t asset=%v err=%v", position, state, code, attempts, released, asset, err)
		}
		return asset
	}
	seedCopyImageRef(t, ctx, tx, owner, product, 0)
	setEnabled := func(enabled bool) {
		t.Helper()
		if _, err := tx.Exec(ctx, `UPDATE app.meli_store_connections SET operations_enabled=$3 WHERE owner_user_id=$1::uuid AND id=(SELECT store_id FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND product_id=$2::uuid)`, owner, product, enabled); err != nil {
			t.Fatal(err)
		}
	}
	setEnabled(false)
	if worked, err := w.step(ctx); worked || err != nil || calls != 0 {
		t.Fatalf("paused image claim: %t %v calls=%d", worked, err, calls)
	}
	setEnabled(true)
	claimed, err := w.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	setEnabled(false)
	if ok, err := w.downloadPermitted(ctx, claimed); ok || err != nil {
		t.Fatalf("paused claimed image permit: %t %v", ok, err)
	}
	if err := w.releaseBeforeDownload(ctx, claimed); err != nil {
		t.Fatal(err)
	}
	check(0, "pending", "store_paused", 0)
	setEnabled(true)
	step()
	seedCopyImageRef(t, ctx, tx, owner, product, 1)
	step()
	first, second := check(0, "ready", "", 1), check(1, "ready", "", 1)
	if *first != *second {
		t.Fatal("same owner original not deduplicated")
	}
	seedCopyImageRef(t, ctx, tx, owner, product, 2)
	w.download = func(context.Context, string) ([]byte, error) { return nil, errCopyImageDownload }
	for i := 1; i <= 3; i++ {
		step()
		if i < 3 {
			check(2, "pending", "download_retry", i)
			if worked, err := w.step(ctx); worked || err != nil {
				t.Fatalf("cooldown bypassed: %t %v", worked, err)
			}
			if _, err := tx.Exec(ctx, "UPDATE app.media_refs SET copy_next_due_at=clock_timestamp()-interval '1 second' WHERE own_product_id=$1::uuid AND position=2", product); err != nil {
				t.Fatal(err)
			}
		} else {
			check(2, "failed", "retry_exhausted", 3)
		}
	}
	seedCopyImageRef(t, ctx, tx, owner, product, 3)
	w.download = func(context.Context, string) ([]byte, error) { return []byte("not an image"), nil }
	step()
	check(3, "failed", "invalid_original", 1)
	seedCopyImageRef(t, ctx, tx, owner, product, 4)
	old, err := w.claim(ctx)
	if err != nil || old.position != 4 {
		t.Fatal("initial claim:", err)
	}
	if _, err := w.claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("live lease reclaimed: %v", err)
	}
	if _, err := tx.Exec(ctx, "UPDATE app.media_refs SET copy_lease_until=clock_timestamp()-interval '1 second' WHERE own_product_id=$1::uuid AND position=4", product); err != nil {
		t.Fatal(err)
	}
	current, err := w.claim(ctx)
	if err != nil || current.lease == old.lease || current.attempts != 2 {
		t.Fatal("expired lease not reclaimed:", err)
	}
	if err := w.finish(ctx, old, first, "", false); err == nil {
		t.Fatal("stale claim attached asset")
	}
	if err := w.finish(ctx, current, first, "", false); err != nil {
		t.Fatal(err)
	}
	check(4, "ready", "", 2)
	seedCopyImageRef(t, ctx, tx, owner, product, 5)
	for i := 1; i <= 3; i++ {
		claim, err := w.claim(ctx)
		if err != nil || claim.closed || claim.attempts != i {
			t.Fatal("crash claim:", err)
		}
		if _, err := tx.Exec(ctx, "UPDATE app.media_refs SET copy_lease_until=clock_timestamp()-interval '1 second' WHERE own_product_id=$1::uuid AND position=5", product); err != nil {
			t.Fatal(err)
		}
	}
	step()
	check(5, "failed", "retry_exhausted", 3)
	seedCopyImageRef(t, ctx, tx, owner, product, 6)
	claim, err := w.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE app.own_products SET revision=2 WHERE id=$1::uuid", product); err != nil {
		t.Fatal(err)
	}
	if err := w.finish(ctx, claim, first, "", false); err != nil {
		t.Fatal(err)
	}
	check(6, "ready", "", 1)
	seedCopyImageRef(t, ctx, tx, owner, product, 7)
	w.download = func(context.Context, string) ([]byte, error) {
		calls++
		return data, nil
	}
	step()
	check(7, "ready", "", 1)
	if calls != 3 {
		t.Fatalf("unexpected source downloads: %d", calls)
	}
	var blocked bool
	if err := tx.QueryRow(ctx, "SELECT publication_blocked FROM app.meli_copy_tasks WHERE product_id=$1::uuid", product).Scan(&blocked); err != nil || !blocked {
		t.Fatalf("publication guard lost: %t %v", blocked, err)
	}
	t.Log("PASS: original dedup, finite retry, stale lease, crash recovery and unrelated product revision tolerance")
}
