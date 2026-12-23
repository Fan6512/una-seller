package meli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
	assert(StoreOperationSettings{true, true, false, true})
	if _, err := s.updateStoreOperationPreference(ctx, owner, store, true, false); err != nil {
		t.Fatal(err)
	}
	assert(StoreOperationSettings{true, false, false, true})
	if err := s.requireStoreMessages(ctx, owner, store); !errors.Is(err, ErrStoreMessagesPaused) {
		t.Fatalf("disabled message gate: %v", err)
	}
	if _, err := s.updateStoreOperationPreference(ctx, owner, store, false, false); err != nil {
		t.Fatal(err)
	}
	assert(StoreOperationSettings{false, false, false, true})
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
	assert(StoreOperationSettings{true, false, false, true})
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
	assert(StoreOperationSettings{true, false, false, true})
	var status string
	if err := db.QueryRow(ctx, "SELECT status FROM app.meli_store_connections WHERE id=$1::uuid", store).Scan(&status); err != nil || status != "disconnected" {
		t.Fatalf("OAuth state modified: status=%q err=%v", status, err)
	}
}

func TestStoreReadPermitAtActualDispatchPostgres(t *testing.T) {
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true}`)) })
	ctx := t.Context()
	orderCtx := withStoreOperationScope(ctx, c.owner, c.store, false)
	messageCtx := withStoreOperationScope(ctx, c.owner, c.store, true)
	var data json.RawMessage
	if _, err := c.service.orderGET(orderCtx, "synthetic", "/marketplace/orders/700", &data); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.updateStoreOperationPreference(ctx, c.owner, c.store, true, false); err != nil {
		t.Fatal(err)
	}
	// Same stale credential/context; the next message page must not dispatch.
	if _, err := c.service.orderGET(messageCtx, "synthetic", "/marketplace/messages/unread", &data); !errors.Is(err, ErrStoreMessagesPaused) || len(c.calls()) != 1 {
		t.Fatalf("paused message sent: %v calls=%d", err, len(c.calls()))
	}
	if _, err := c.service.orderGET(orderCtx, "synthetic", "/marketplace/orders/701", &data); err != nil || len(c.calls()) != 2 {
		t.Fatalf("order blocked by message-only pause: %v", err)
	}
	if _, err := c.service.updateStoreOperationPreference(ctx, c.owner, c.store, false, false); err != nil {
		t.Fatal(err)
	}
	var sent bool
	billingCtx := withBillingRequestMarker(orderCtx, &sent)
	if _, err := c.service.orderGET(billingCtx, "synthetic", "/marketplace/orders/702", &data); !errors.Is(err, ErrStoreOperationsPaused) || len(c.calls()) != 2 || sent {
		t.Fatalf("paused store sent: %v calls=%d", err, len(c.calls()))
	}
	if _, err := c.service.updateStoreOperationPreference(ctx, c.owner, c.store, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.orderGET(billingCtx, "synthetic", "/marketplace/orders/702", &data); err != nil || len(c.calls()) != 3 || !sent {
		t.Fatalf("resumed order failed: %v calls=%d", err, len(c.calls()))
	}
	if _, err := c.service.orderGET(withStoreOperationScope(ctx, "9f25a96b-321b-411b-bc4a-99fa9c65bf42", c.store, false), "synthetic", "/marketplace/orders/703", &data); !errors.Is(err, ErrStoreNotFound) || len(c.calls()) != 3 {
		t.Fatalf("cross owner dispatch: %v calls=%d", err, len(c.calls()))
	}
}

func TestStoreActionPriority(t *testing.T) {
	for _, row := range []struct {
		p        StoreOperationSettings
		action   storeBusinessAction
		messages bool
		want     error
	}{
		{StoreOperationSettings{false, false, true, false}, storePublish, false, ErrStoreOperationsPaused},
		{StoreOperationSettings{true, false, true, false}, storePublish, false, ErrStoreReadOnly},
		{StoreOperationSettings{true, true, false, false}, storePublish, false, ErrStorePublicationDisabled},
		{StoreOperationSettings{true, true, true, false}, storeSafeRead, true, nil},
		{StoreOperationSettings{true, false, true, false}, storeSafeRead, true, ErrStoreMessagesPaused},
		{StoreOperationSettings{true, true, true, true}, storePlatformSideEffect, true, ErrStoreReadOnly},
		{StoreOperationSettings{true, true, false, false}, storePlatformSideEffect, true, nil},
		{StoreOperationSettings{true, true, false, true}, storePublish, false, nil},
	} {
		if err := row.p.permit(row.action, row.messages); !errors.Is(err, row.want) {
			t.Fatalf("%+v: got %v want %v", row, err, row.want)
		}
	}
}

func TestStoreReadOnlyActualDispatchPostgres(t *testing.T) {
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true}`)) })
	ctx := t.Context()
	safe := withStoreOperationScope(ctx, c.owner, c.store, false)
	side := withStoreActionScope(ctx, c.owner, c.store, storePlatformSideEffect, true)
	publish := withStoreActionScope(ctx, c.owner, c.store, storePublish, false)
	var data json.RawMessage
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "read_only", true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "publication", false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.orderGET(safe, "synthetic", "/marketplace/orders/700", &data); err != nil || len(c.calls()) != 1 {
		t.Fatal("safe sync blocked", err)
	}
	if _, err := c.service.orderGET(side, "synthetic", "/marketplace/messages/packs/700", &data); !errors.Is(err, ErrStoreReadOnly) || len(c.calls()) != 1 {
		t.Fatal("side effect escaped", err)
	}
	if _, err := c.service.orderGET(publish, "synthetic", "/marketplace/items/MLB123", &data); !errors.Is(err, ErrStoreReadOnly) || len(c.calls()) != 1 {
		t.Fatal("publish policy precedence", err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "read_only", false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.orderGET(publish, "synthetic", "/marketplace/items/MLB123", &data); !errors.Is(err, ErrStorePublicationDisabled) || len(c.calls()) != 1 {
		t.Fatal("publication off ignored", err)
	}
	if _, err := c.service.orderGET(side, "synthetic", "/marketplace/messages/packs/700", &data); err != nil || len(c.calls()) != 2 {
		t.Fatal("publication off blocked other authorized actions", err)
	}
}
