package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func wb06LegacySource(owner, merchant, root, siteItem string) ImportSource {
	return ImportSource{
		Key:    ImportSourceKey{owner, merchant, "legacy", root},
		Legacy: &ImportSourceItem{ID: root, Site: "CBT", Seller: json.Number(merchant)},
		Aliases: []ImportSourceAlias{
			{Item: ImportSourceItem{ID: siteItem, Site: siteItem[:3]}},
		},
	}
}

func wb06UPSource(owner, merchant, family string) ImportSource {
	return ImportSource{
		Key:                          ImportSourceKey{owner, merchant, "up", family},
		RequiresLegacyReconciliation: true,
		Variants: []ImportSourceVariant{
			{
				UP:      ImportSourceUP{ID: "U1", Seller: json.Number(merchant), Family: json.Number(family)},
				Parents: []ImportSourceItem{{ID: "CBT11", Site: "CBT", Seller: json.Number(merchant)}},
				Aliases: []ImportSourceAlias{{Item: ImportSourceItem{ID: "MLM11", Site: "MLM", UP: "MLMU11"}}},
			},
			{
				UP:      ImportSourceUP{ID: "U2", Seller: json.Number(merchant), Family: json.Number(family)},
				Parents: []ImportSourceItem{{ID: "CBT12", Site: "CBT", Seller: json.Number(merchant)}},
				Aliases: []ImportSourceAlias{{Item: ImportSourceItem{ID: "MLB12", Site: "MLB", UP: "MLBU12"}}},
			},
		},
	}
}

func wb06CompletedMigration(root string) *ImportSourceMigration {
	stamp := time.Date(2026, 4, 20, 20, 16, 14, 0, time.UTC)
	raw, _ := json.Marshal(stamp)
	return &ImportSourceMigration{
		LegacyParent: root,
		Site:         "CBT",
		Completed:    raw,
		Activated:    raw,
		Variants: []ImportMigratedVariant{
			{Variation: "9007199254740993", Parent: "CBT11", UP: "U1", Status: "completed", Completed: &stamp},
			{Variation: "9007199254740994", Parent: "CBT12", UP: "U2", Status: "completed", Completed: &stamp},
		},
	}
}

func TestWB06ImportIdentityTransactionalHistory(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(c, `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, owner); err != nil {
			t.Errorf("WB-06 fixture cleanup: %v", err)
		}
	})
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	var creations atomic.Int32
	create := func(ctx context.Context, tx pgx.Tx) (string, error) {
		creations.Add(1)
		var id string
		err := tx.QueryRow(ctx, `INSERT INTO app.own_products
 (owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($1::uuid,'mercadolibre','MLM','https://example.invalid/source','source','original') RETURNING id::text`, owner).Scan(&id)
		return id, err
	}
	legacy := wb06LegacySource(owner, merchant, "CBT90", "MLM90")
	// Concurrent callers must share one product. A new Service instance
	// shares the DB row lock, not an in-process mutex.
	s2, err := NewService(db, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		result importIdentityResult
		err    error
	}
	answers := make(chan answer, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			service := s
			if i%2 == 1 {
				service = s2
			}
			got, err := service.commitImportIdentity(ctx, owner, store, legacy, nil, create)
			answers <- answer{got, err}
		}(i)
	}
	wg.Wait()
	close(answers)
	product := ""
	created := 0
	for a := range answers {
		if a.err != nil || a.result.productID == "" {
			t.Fatalf("concurrent import: %+v", a)
		}
		if product != "" && a.result.productID != product {
			t.Fatal("concurrent import created different products")
		}
		product = a.result.productID
		if a.result.created {
			created++
		}
	}
	if created != 1 || creations.Load() != 1 {
		t.Fatalf("created=%d factory=%d", created, creations.Load())
	}
	if _, err := db.Exec(ctx, `UPDATE app.own_products SET title='merchant edited',revision=7 WHERE id=$1::uuid`, product); err != nil {
		t.Fatal(err)
	}
	var added time.Time
	if err := db.QueryRow(ctx, `SELECT created_at FROM app.own_products WHERE id=$1::uuid`, product).Scan(&added); err != nil {
		t.Fatal(err)
	}
	legacy.Aliases = append(legacy.Aliases, ImportSourceAlias{Item: ImportSourceItem{ID: "MLB90", Site: "MLB"}})
	again, err := s.commitImportIdentity(ctx, owner, store, legacy, nil, create)
	if err != nil || again.productID != product || again.created {
		t.Fatalf("repeat import: %+v %v", again, err)
	}
	up := wb06UPSource(owner, merchant, "500")
	if _, err := s.commitImportIdentity(ctx, owner, store, up, nil, create); !errors.Is(err, ErrImportHistoryRequired) {
		t.Fatalf("missing history accepted: %v", err)
	}
	migrated := up
	migrated.Migration = wb06CompletedMigration("CBT90")
	checks := map[string]importLegacyCheck{"CBT90": {migrated: &migrated}}
	// The proof list was collected before a new Legacy identity appeared.
	second := wb06LegacySource(owner, merchant, "CBT91", "MLM91")
	other, err := s.commitImportIdentity(ctx, owner, store, second, nil, create)
	if err != nil || !other.created {
		t.Fatalf("new legacy: %+v %v", other, err)
	}
	if _, err := s.commitImportIdentity(ctx, owner, store, up, checks, create); !errors.Is(err, ErrImportHistoryRequired) {
		t.Fatalf("stale history snapshot accepted: %v", err)
	}
	checks["CBT91"] = importLegacyCheck{notStarted: true}
	// Two old products claiming the same Family must not be auto-merged.
	secondMigrated := up
	secondMigrated.Migration = wb06CompletedMigration("CBT91")
	checks["CBT91"] = importLegacyCheck{migrated: &secondMigrated}
	if _, err := s.commitImportIdentity(ctx, owner, store, up, checks, create); !errors.Is(err, ErrImportIdentityConflict) {
		t.Fatalf("multiple old products silently merged: %v", err)
	}
	checks["CBT91"] = importLegacyCheck{notStarted: true}
	got, err := s.commitImportIdentity(ctx, owner, store, up, checks, create)
	if err != nil || got.productID != product || got.created || creations.Load() != 2 {
		t.Fatalf("migration did not reuse original product: %+v %v factory=%d", got, err, creations.Load())
	}
	var title string
	var revision int
	var nowAdded time.Time
	if err := db.QueryRow(ctx, `SELECT title,revision,created_at FROM app.own_products WHERE id=$1::uuid`, product).Scan(&title, &revision, &nowAdded); err != nil {
		t.Fatal(err)
	}
	if title != "merchant edited" || revision != 7 || !added.Equal(nowAdded) {
		t.Fatalf("repeat import overwrote existing product: %q %d %v", title, revision, nowAdded)
	}
	var proof string
	if err := db.QueryRow(ctx, `SELECT migration_evidence->'new_items'->0->>'variation_id'
 FROM app.meli_import_identities WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND identity_kind='legacy'
 AND identity_value='CBT90'`, owner, merchant).Scan(&proof); err != nil || proof != "9007199254740993" {
		t.Fatalf("old migration proof lost: %q %v", proof, err)
	}
	// Now CBT90 is resolved; only CBT91 requires an explicit fresh check.
	delete(checks, "CBT90")
	got, err = s.commitImportIdentity(ctx, owner, store, up, checks, create)
	if err != nil || got.productID != product || got.created {
		t.Fatalf("UP repeat import: %+v %v", got, err)
	}
	conflict := wb06UPSource(owner, merchant, "501")
	if _, err := s.commitImportIdentity(ctx, owner, store, conflict, checks, create); !errors.Is(err, ErrImportIdentityConflict) {
		t.Fatalf("different Family silently merged: %v", err)
	}
	if _, err := s.commitImportIdentity(ctx, owner, store, legacy, nil, create); err != nil {
		t.Fatalf("historical Legacy repeat: %v", err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM app.own_products WHERE id=$1::uuid`, product); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_import_identities WHERE own_product_id=$1::uuid`, product).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("deletion did not release claims: %d %v", remaining, err)
	}
}

func TestWB06ImportIdentityRollbackAndOwnerIsolation(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(c, `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, owner); err != nil {
			t.Errorf("WB-06 fixture cleanup: %v", err)
		}
	})
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	legacy := wb06LegacySource(owner, merchant, "CBT90", "MLM90")
	fail := errors.New("forced factory failure")
	create := func(ctx context.Context, tx pgx.Tx) (string, error) {
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($1::uuid,'mercadolibre','MLM','https://example.invalid/source','source','rollback')`, owner)
		if err != nil {
			return "", err
		}
		return "", fail
	}
	if _, err := s.commitImportIdentity(ctx, owner, store, legacy, nil, create); !errors.Is(err, fail) {
		t.Fatalf("factory failure not propagated: %v", err)
	}
	for _, table := range []string{"app.own_products", "app.meli_import_identities"} {
		var count int
		if err := db.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s WHERE owner_user_id=$1::uuid", table), owner).Scan(&count); err != nil || count != 0 {
			t.Fatalf("rollback %s: count=%d err=%v", table, count, err)
		}
	}
	var stranger string
	if err := db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&stranger); err != nil {
		t.Fatal(err)
	}
	foreign := legacy
	foreign.Key.Owner = stranger
	if _, err := s.commitImportIdentity(ctx, stranger, store, foreign, nil, create); !errors.Is(err, ErrStoreNotFound) {
		t.Fatalf("cross-owner store accepted: %v", err)
	}

	newProduct := func(ctx context.Context, tx pgx.Tx) (string, error) {
		var id string
		err := tx.QueryRow(ctx, `INSERT INTO app.own_products
 (owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($1::uuid,'mercadolibre','MLM','https://example.invalid/source','source','new') RETURNING id::text`, owner).Scan(&id)
		return id, err
	}
	first, err := s.commitImportIdentity(ctx, owner, store, legacy, nil, newProduct)
	if err != nil || !first.created {
		t.Fatalf("first merchant import: %+v %v", first, err)
	}
	var otherStore string
	otherMerchant := merchant + "1"
	if err := db.QueryRow(ctx, `INSERT INTO app.meli_store_connections
 (owner_user_id,seller_id,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
 SELECT owner_user_id,$2,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status
 FROM app.meli_store_connections WHERE id=$1::uuid RETURNING id::text`, store, otherMerchant).Scan(&otherStore); err != nil {
		t.Fatal(err)
	}
	secondSource := wb06LegacySource(owner, otherMerchant, "CBT90", "MLM90")
	second, err := s.commitImportIdentity(ctx, owner, otherStore, secondSource, nil, newProduct)
	if err != nil || !second.created || second.productID == first.productID {
		t.Fatalf("different merchant was merged: %+v %v", second, err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_import_identities
 (owner_user_id,merchant_id,identity_kind,identity_value,own_product_id)
 VALUES ($1::uuid,$2,'legacy','CBT99',$3::uuid)`, stranger, merchant, first.productID); err == nil {
		t.Fatal("cross-owner product claim accepted by database")
	}
}
