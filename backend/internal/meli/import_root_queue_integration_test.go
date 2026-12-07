package meli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWB06RootQueueResumeAndFencing(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(c, `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, owner); err != nil {
			t.Error(err)
		}
	})
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLM','https://example.invalid/source','source','original')`, owner, id)
		return err
	}
	if _, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, "CBT90", "MLM90"), nil, create); err != nil {
		t.Fatal(err)
	}
	if err := s.seedImportRootChecks(ctx, owner, store); err != nil {
		t.Fatal(err)
	}
	first, err := s.claimImportRootCheck(ctx, owner, store)
	if err != nil || first == nil || first.root != "CBT90" {
		t.Fatalf("claim: %+v %v", first, err)
	}
	s2, err := NewService(db, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := s2.claimImportRootCheck(ctx, owner, store); err != nil || other != nil {
		t.Fatalf("live lease claimed twice: %+v %v", other, err)
	}
	if err := s2.seedImportRootChecks(ctx, owner, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET lease_until=clock_timestamp()-interval '1 second'
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id='CBT90'`, owner, merchant); err != nil {
		t.Fatal(err)
	}
	second, err := s2.claimImportRootCheck(ctx, owner, store)
	if err != nil || second == nil || second.generation != first.generation+1 {
		t.Fatalf("resume: %+v %v", second, err)
	}
	if err := s.deferImportRootCheck(ctx, *first, time.Minute, "transient"); !errors.Is(err, errImportRootLeaseLost) {
		t.Fatalf("stale worker updated queue: %v", err)
	}
	if err := s2.deferImportRootCheck(ctx, *second, time.Hour, "rate_limited"); err != nil {
		t.Fatal(err)
	}
	if err := s.seedImportRootChecks(ctx, owner, store); err != nil {
		t.Fatal(err)
	}
	if other, err := s.claimImportRootCheck(ctx, owner, store); err != nil || other != nil {
		t.Fatalf("reseed reset 429 cooldown: %+v %v", other, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET next_check_at=clock_timestamp()-interval '1 second'
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id='CBT90'`, owner, merchant); err != nil {
		t.Fatal(err)
	}
	third, err := s.claimImportRootCheck(ctx, owner, store)
	if err != nil || third == nil || third.generation != second.generation+1 {
		t.Fatalf("retry after cooldown: %+v %v", third, err)
	}
	// Delete/recreate the root task: generation alone could repeat, so the
	// original queue UUID must also be fenced.
	if _, err := db.Exec(ctx, `DELETE FROM app.meli_import_root_checks
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id='CBT90'`, owner, merchant); err != nil {
		t.Fatal(err)
	}
	if err := s2.seedImportRootChecks(ctx, owner, store); err != nil {
		t.Fatal(err)
	}
	fresh, err := s2.claimImportRootCheck(ctx, owner, store)
	if err != nil || fresh == nil || fresh.generation != first.generation || fresh.queueID == first.queueID {
		t.Fatalf("recreated queue: %+v %v", fresh, err)
	}
	if err := s.deferImportRootCheck(ctx, *first, time.Minute, "transient"); !errors.Is(err, errImportRootLeaseLost) {
		t.Fatalf("ABA stale worker updated new queue: %v", err)
	}
	// Queue existence never replaces official evidence.
	if _, err := s.commitImportIdentity(ctx, owner, store, wb06UPSource(owner, merchant, "500"), nil, create); !errors.Is(err, ErrImportHistoryRequired) {
		t.Fatalf("queue state accepted as evidence: %v", err)
	}
}
