package meli

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStoreSiteVisibilityPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PostgreSQL integration requires TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 2; i++ {
		if err := migrations.Apply(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	newOwner := func() string {
		var id string
		if err := db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	owner, stranger := newOwner(), newOwner()
	defer func() {
		clean, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_, _ = db.Exec(clean, "DELETE FROM app.meli_store_connections WHERE owner_user_id=$1::uuid", owner)
		_, _ = db.Exec(clean, "DELETE FROM app.users WHERE id IN ($1::uuid,$2::uuid)", owner, stranger)
	}()
	var storeID string
	const seed = `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,marketplaces,marketplaces_status,status)
VALUES($1,gen_random_uuid()::text,'[{"site_id":"MLB"},{"site_id":"MLM"}]'::jsonb,'verified','disconnected')
RETURNING id::text`
	if err := db.QueryRow(ctx, seed, owner).Scan(&storeID); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "INSERT INTO app.user_hidden_store_sites(owner_user_id,store_id,site_id) VALUES($1,$2,'MLB')", stranger, storeID)
	var constraint *pgconn.PgError
	if !errors.As(err, &constraint) || constraint.Code != "23503" || constraint.ConstraintName != "user_hidden_store_sites_store_owner_fk" {
		t.Fatalf("database must reject cross-owner pairs: %v", err)
	}
	a, b := &Service{db: db}, &Service{db: db}
	for i := 0; i < 2; i++ {
		if err := a.SetStoreSiteVisible(ctx, owner, storeID, "MLB", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SetStoreSiteVisible(ctx, owner, storeID, "MLM", false); err != nil {
		t.Fatal(err)
	}
	want := []HiddenStoreSite{{StoreID: storeID, SiteID: "MLB"}, {StoreID: storeID, SiteID: "MLM"}}
	if got, err := a.HiddenStoreSites(ctx, owner); err != nil || !slices.Equal(got, want) {
		t.Fatalf("point edits must preserve both sites: %+v, %v", got, err)
	}
	if got, err := b.HiddenStoreSites(ctx, stranger); err != nil || len(got) != 0 {
		t.Fatalf("foreign owner read: %+v, %v", got, err)
	}
	if err := b.SetStoreSiteVisible(ctx, stranger, storeID, "MLB", true); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("foreign owner write: %v", err)
	}
	if err := b.SetStoreSiteVisible(ctx, owner, storeID, "MLA", false); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("site outside verified mapping: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := b.SetStoreSiteVisible(ctx, owner, storeID, "MLB", true); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := a.HiddenStoreSites(ctx, owner); err != nil || !slices.Equal(got, want[1:]) {
		t.Fatalf("show clears only requested site: %+v, %v", got, err)
	}
}
