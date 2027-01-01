package media

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestAssetServicePostgresVerifiedLifecycle(t *testing.T) {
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
	const owner = "2a9c0000-0000-4000-8000-000000000091"
	const other = "2a9c0000-0000-4000-8000-000000000092"
	if _, err := tx.Exec(ctx, `INSERT INTO app.users(id) VALUES ($1::uuid),($2::uuid)`, owner, other); err != nil {
		t.Fatal(err)
	}
	objects := &assetTestObjects{testPrivateObjects: &testPrivateObjects{data: map[string][]byte{}}}
	service := newAssetService(tx, "test-profile", objects)
	data := testStorePNG(t)
	first, err := service.SaveOriginal(ctx, owner, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.SaveOriginal(ctx, owner, bytes.NewReader(data))
	if err != nil || first != second {
		t.Fatalf("metadata dedup failed: %v", err)
	}
	original, _, err := InspectOriginal(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := service.FindVerifiedOriginal(ctx, owner, original.SHA256); err != nil || got != first {
		t.Fatal("PG verified digest lookup", got, err)
	}
	if _, err := service.FindVerifiedOriginal(ctx, other, original.SHA256); !errors.Is(err, ErrAssetNotFound) {
		t.Fatal("PG cross-owner digest lookup", err)
	}
	third, err := service.SaveOriginal(ctx, other, bytes.NewReader(data))
	if err != nil || third == first {
		t.Fatalf("owner isolation failed: %v", err)
	}
	if _, err := service.SignedRead(ctx, other, first); !errors.Is(err, ErrAssetNotFound) || objects.signs != 0 {
		t.Fatal("cross-owner asset resolved")
	}
	if _, err := service.SignedRead(ctx, owner, first); err != nil || objects.signs != 1 {
		t.Fatalf("owner signed read failed: %v", err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.media_assets WHERE owner_user_id IN ($1::uuid,$2::uuid)`, owner, other).Scan(&count); err != nil || count != 2 {
		t.Fatalf("unexpected metadata count: %d, %v", count, err)
	}

	// The same intake path is used by the copy worker and reviewed collected images.
	// COS must not reinterpret IDs or deduplicate against a different namespace.
	fixture := newCOSFixture(t)
	cosService, err := newCOSAssetService(tx, testCOSConfig(), fixture)
	if err != nil {
		t.Fatal(err)
	}
	cosID, err := cosService.SaveOriginal(ctx, owner, bytes.NewReader(data))
	if err != nil || cosID == first {
		t.Fatal("COS namespace isolation", err)
	}
	if again, err := cosService.SaveOriginal(ctx, owner, bytes.NewReader(data)); err != nil || again != cosID || fixture.created != 1 || fixture.puts != 1 {
		t.Fatal("COS deduplication", err)
	}
	if _, err := cosService.SignedRead(ctx, other, cosID); !errors.Is(err, ErrAssetNotFound) {
		t.Fatal("COS cross-owner read")
	}
	if _, err := cosService.SignedRead(ctx, owner, first); !errors.Is(err, ErrOriginalStorage) {
		t.Fatal("COS remapped old asset")
	}
	previewConfig := testCOSConfig()
	previewConfig.PreviewOrigin = previewOrigin
	fixture.rules = previewRule
	previewService, err := newCOSAssetService(tx, previewConfig, fixture)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := previewService.SignedRead(ctx, other, cosID); !errors.Is(err, ErrAssetNotFound) || fixture.previewProbes != 0 {
		t.Fatal("cross-owner preview probe")
	}
	if read, err := previewService.SignedRead(ctx, owner, cosID); err != nil || read.ExpiresInSeconds != 60 || fixture.previewProbes != 1 {
		t.Fatal("COS owner preview", err)
	}
	usage, err := cosService.Usage(ctx, owner)
	if err != nil || usage != (Usage{Assets: 1, Bytes: int64(len(data))}) {
		t.Fatal("unexpected profile usage", usage, err)
	}
	product := seedCopyImageProduct(t, ctx, tx, owner)
	if _, err := tx.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,variant_key,position,asset_id,state)
 VALUES($1::uuid,$2::uuid,'',0,$3::uuid,'ready'),($1::uuid,$2::uuid,'0123456789abcdef0123456789abcdef',0,$3::uuid,'ready')`, owner, product, cosID); err != nil {
		t.Fatal(err)
	}
	usage, err = cosService.Usage(ctx, owner)
	if err != nil || usage != (Usage{Assets: 1, Bytes: int64(len(data)), Refs: 2, ReferencedAssets: 1, ReferencedBytes: int64(len(data))}) {
		t.Fatal("shared original counted twice", usage, err)
	}
	fixture.public = true
	if _, err := cosService.SaveOriginal(ctx, other, bytes.NewReader(data)); err == nil {
		t.Fatal("COS public object persisted")
	}
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM app.media_assets WHERE storage_profile=$1 AND owner_user_id=$2::uuid", cosService.profile, other).Scan(&count); err != nil || count != 0 {
		t.Fatal("COS private check must precede insert", err)
	}
}
