package collections_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestIndependentMediaOwnerAndImmutability(t *testing.T) {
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
	tx, err := store.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	const owner = "2a9c0000-0000-4000-8000-000000000081"
	const other = "2a9c0000-0000-4000-8000-000000000082"
	if _, err := tx.Exec(ctx, `INSERT INTO app.users(id) VALUES ($1::uuid),($2::uuid)`, owner, other); err != nil {
		t.Fatal(err)
	}
	var product, asset string
	if err := tx.QueryRow(ctx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($1::uuid,'mercadolibre','MLM','https://example.invalid/p','source','product') RETURNING id::text`, owner).Scan(&product); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	if err := tx.QueryRow(ctx, `INSERT INTO app.media_assets(owner_user_id,sha256,storage_profile,object_key,byte_size,content_type,width,height)
 VALUES ($1::uuid,$2,'test','originals/'||$1::uuid::text||'/'||$2,100,'image/png',10,10) RETURNING id::text`, other, hash).Scan(&asset); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SAVEPOINT rejected_ref"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,position,asset_id,state)
 VALUES ($1::uuid,$2::uuid,0,$3::uuid,'ready')`, owner, product, asset); err == nil {
		t.Fatal("cross-owner media asset accepted")
	}
	if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT rejected_ref"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.media_assets SET width=11 WHERE id=$1::uuid`, asset); err == nil {
		t.Fatal("original metadata mutated")
	}
	if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT rejected_ref"); err != nil {
		t.Fatal(err)
	}
	// The asset is deliberately unreferenced here: only the immutable
	// trigger, not the foreign key, can prevent deletion.
	for _, statement := range []string{
		"DELETE FROM app.media_assets WHERE id=$1::uuid",
		"TRUNCATE app.media_assets CASCADE",
	} {
		var err error
		if strings.HasPrefix(statement, "DELETE") {
			_, err = tx.Exec(ctx, statement, asset)
		} else {
			_, err = tx.Exec(ctx, statement)
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "media_original_immutable" {
			t.Fatalf("immutable deletion guard failed: %v", err)
		}
		if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT rejected_ref"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,position,source_url)
 VALUES ($1::uuid,$2::uuid,0,'https://example.invalid/image.png')`, owner, product); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO app.media_assets(owner_user_id,sha256,storage_profile,object_key,byte_size,content_type,width,height)
 VALUES ($1::uuid,$2,'test','originals/'||$1::uuid::text||'/'||$2,100,'image/png',10,10) RETURNING id::text`, owner, hash).Scan(&asset); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.media_refs SET asset_id=$3::uuid,state='ready'
 WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND position=0`, owner, product, asset); err != nil {
		t.Fatal(err)
	}
}
