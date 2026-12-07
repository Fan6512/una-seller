package meli

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Executed in the existing CI before/after a real PostgreSQL 17 container
// stop/start. Persist a live claim, explicit negative and merchant 429 delay.
func TestWB06RootWorkerPostgresRestart(t *testing.T) {
	phase := os.Getenv("TEST_RESTART_PHASE")
	if phase == "" {
		t.Skip("executed separately with a real PostgreSQL restart")
	}
	if phase != "before" && phase != "after" {
		t.Fatalf("invalid restart phase %q", phase)
	}
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Fatal("TEST_DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := NewService(db, Config{ClientID: "synthetic", ClientSecret: "synthetic",
		RedirectURI:        "https://example.invalid" + CallbackPath,
		TokenEncryptionKey: base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))})
	if err != nil {
		t.Fatal(err)
	}
	const owner = "3b1c0000-0000-4000-8000-0000000000e1"
	const store = "3b1c0000-0000-4000-8000-0000000000e2"
	const merchant = "900889"
	clean := func() {
		for _, query := range []string{
			"DELETE FROM app.own_products WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.meli_store_connections WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.users WHERE id=$1::uuid",
		} {
			if _, err := db.Exec(ctx, query, owner); err != nil {
				t.Errorf("restart fixture cleanup: %v", err)
			}
		}
	}
	if phase == "before" {
		if err := migrations.Apply(ctx, db); err != nil {
			t.Fatal(err)
		}
		clean()
		access, err := s.cipher.Seal("synthetic_restart_access", tokenAAD(owner, merchant, "access"))
		if err != nil {
			t.Fatal(err)
		}
		refresh, err := s.cipher.Seal("synthetic_restart_refresh", tokenAAD(owner, merchant, "refresh"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO app.users(id) VALUES($1::uuid)`, owner); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO app.meli_store_connections
 (id,owner_user_id,seller_id,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
 VALUES ($1::uuid,$2::uuid,$3,$4,$5,now()+interval '1 hour',
 '[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]','verified')`, store, owner, merchant, access, refresh); err != nil {
			t.Fatal(err)
		}
		create := func(ctx context.Context, tx pgx.Tx, id string) error {
			_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLB','https://example.invalid/'||$2::uuid::text,'source','edited')`, owner, id)
			return err
		}
		for _, root := range []string{"90", "91", "92"} {
			if _, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, "CBT"+root, "MLB"+root), nil, create); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.seedImportRootChecks(ctx, owner, store); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET next_check_at=clock_timestamp()-interval '1 minute'
 WHERE owner_user_id=$1::uuid AND root_item_id='CBT90'`, owner); err != nil {
			t.Fatal(err)
		}
		lease, err := s.claimImportRootCheck(ctx, owner, store)
		if err != nil || lease == nil || lease.root != "CBT90" {
			t.Fatalf("restart claim: %+v %v", lease, err)
		}
		if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET lease_until=clock_timestamp()+interval '10 minutes'
 WHERE owner_user_id=$1::uuid AND root_item_id='CBT90'`, owner); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET state='not_started',observed_at=clock_timestamp(),
 evidence='{"item_id":"CBT91","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}',
 next_check_at=clock_timestamp()+interval '1 hour' WHERE owner_user_id=$1::uuid AND root_item_id='CBT91'`, owner); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET last_error='rate_limited',next_check_at=clock_timestamp()+interval '10 minutes'
 WHERE owner_user_id=$1::uuid AND root_item_id='CBT92'`, owner); err != nil {
			t.Fatal(err)
		}
		return
	}
	defer clean()
	if err := s.CheckImportRootWorkerSchema(ctx); err != nil {
		t.Fatal(err)
	}
	held := importRootLease{owner: owner, store: store, merchant: merchant, root: "CBT90"}
	var live bool
	if err := db.QueryRow(ctx, `SELECT queue_id::text,lease_generation,state='checking' AND lease_until>clock_timestamp()
 FROM app.meli_import_root_checks WHERE owner_user_id=$1::uuid AND root_item_id='CBT90'`, owner).Scan(&held.queueID, &held.generation, &live); err != nil ||
		!live || held.generation != 1 {
		t.Fatalf("pre-restart live lease lost: %+v %t %v", held, live, err)
	}
	var negatives, cooldowns int
	if err := db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state='not_started' AND evidence->>'item_id'='CBT91' AND observed_at IS NOT NULL),
 count(*) FILTER (WHERE state='pending' AND last_error='rate_limited' AND next_check_at>clock_timestamp())
 FROM app.meli_import_root_checks WHERE owner_user_id=$1::uuid`, owner).Scan(&negatives, &cooldowns); err != nil || negatives != 1 || cooldowns != 1 {
		t.Fatalf("persistent observations/cooldown lost: %d %d %v", negatives, cooldowns, err)
	}
	// Simulate lease expiry after the crashed process. The surviving merchant
	// cooldown must still prevent any root request.
	if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET lease_until=clock_timestamp()-interval '1 second'
 WHERE owner_user_id=$1::uuid AND root_item_id='CBT90'`, owner); err != nil {
		t.Fatal(err)
	}
	if other, err := s.claimImportRootCheck(ctx, owner, store); err != nil || other != nil {
		t.Fatalf("restart bypassed cooldown: %+v %v", other, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET next_check_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND root_item_id='CBT92'`, owner); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.claimImportRootCheck(ctx, owner, store)
	if err != nil || fresh == nil || fresh.root != held.root || fresh.queueID != held.queueID || fresh.generation != held.generation+1 {
		t.Fatalf("expired claim did not resume: %+v %v", fresh, err)
	}
	if err := s.deferImportRootCheck(ctx, held, time.Minute, "interrupted"); !errors.Is(err, errImportRootLeaseLost) {
		t.Fatalf("pre-restart worker touched new lease: %v", err)
	}
	if err := s.deferImportRootCheck(ctx, *fresh, time.Minute, "interrupted"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_import_root_checks WHERE owner_user_id=$1::uuid`, owner).Scan(&count); err != nil || count != 3 {
		t.Fatalf("restart duplicated queue rows: %d %v", count, err)
	}
}
