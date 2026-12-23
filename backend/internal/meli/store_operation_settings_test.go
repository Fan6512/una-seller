package meli

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStoreOperationPreferencePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PostgreSQL integration requires TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var owner, store string
	if err := db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	defer func() {
		clean, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(clean, "DELETE FROM app.meli_store_connections WHERE owner_user_id=$1::uuid", owner); err != nil {
			t.Error(err)
		}
		if _, err := db.Exec(clean, "DELETE FROM app.users WHERE id=$1::uuid", owner); err != nil {
			t.Error(err)
		}
	}()
	if err := db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status)
VALUES ($1,gen_random_uuid()::text,'disconnected') RETURNING id::text`, owner).Scan(&store); err != nil {
		t.Fatal(err)
	}
	s := &Service{db: db}
	assert := func(want StoreOperationSettings) {
		t.Helper()
		got, err := s.readStoreOperationSettings(ctx, owner, store)
		if err != nil || got != want {
			t.Fatalf("settings=%+v want=%+v err=%v", got, want, err)
		}
	}
	assert(StoreOperationSettings{true, true})
	if _, err := s.updateStoreOperationPreference(ctx, owner, store, true, false); err != nil {
		t.Fatal(err)
	}
	assert(StoreOperationSettings{true, false})
	if err := s.requireStoreMessages(ctx, owner, store); !errors.Is(err, ErrStoreMessagesPaused) {
		t.Fatalf("disabled message gate: %v", err)
	}
	if _, err := s.updateStoreOperationPreference(ctx, owner, store, false, false); err != nil {
		t.Fatal(err)
	}
	assert(StoreOperationSettings{false, false})
	if _, err := s.RequireStoreConnection(ctx, owner, store); !errors.Is(err, ErrStoreOperationsPaused) {
		t.Fatalf("paused store connection: %v", err)
	}
	if err := s.ForceRefresh(ctx, owner, store); !errors.Is(err, ErrStoreOperationsPaused) {
		t.Fatalf("paused forced refresh: %v", err)
	}
	if err := s.requireStoreMessages(ctx, owner, store); !errors.Is(err, ErrStoreOperationsPaused) {
		t.Fatalf("paused store message gate: %v", err)
	}
	if _, err := s.updateStoreOperationPreference(ctx, owner, store, false, true); err != nil {
		t.Fatal(err)
	}
	assert(StoreOperationSettings{true, false})
	var other string
	if err := db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := s.updateStoreOperationPreference(ctx, other, store, true, true); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("cross-owner update: %v", err)
	}
	if _, err := s.readStoreOperationSettings(ctx, other, store); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("cross-owner read: %v", err)
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	assert(StoreOperationSettings{true, false})
	var status string
	if err := db.QueryRow(ctx, "SELECT status FROM app.meli_store_connections WHERE id=$1::uuid", store).Scan(&status); err != nil || status != "disconnected" {
		t.Fatalf("OAuth state modified: status=%q err=%v", status, err)
	}
}
