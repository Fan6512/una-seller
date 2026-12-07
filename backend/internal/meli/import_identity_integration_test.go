package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// The phase 2A tests use synthetic identity evidence. The production-facing
// internal entry point must use commitPreparedImportIdentity instead.
func (s *Service) commitImportIdentity(ctx context.Context, owner, store string, source ImportSource, checks map[string]importLegacyCheck,
	create func(context.Context, pgx.Tx, string) error,
) (importIdentityResult, error) {
	return s.commitImportIdentityChecked(ctx, owner, store, source, checks, create, func(tokenSnapshot) error { return nil })
}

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
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		creations.Add(1)
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLM','https://example.invalid/source','source','original')`, owner, id)
		return err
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
		t.Fatalf("changed unresolved-root set accepted: %v", err)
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
	// Each historical read remains valid by itself, but conflicts with the
	// current Family membership or the ownership of a shared alias.
	for _, tc := range []struct {
		name   string
		change func(*ImportSource)
	}{
		{"extra Siteless member", func(source *ImportSource) {
			source.Variants = append(source.Variants, ImportSourceVariant{
				UP:      ImportSourceUP{ID: "U3", Seller: json.Number(merchant), Family: "500"},
				Parents: []ImportSourceItem{{ID: "CBT13", Site: "CBT", Seller: json.Number(merchant)}},
				Aliases: []ImportSourceAlias{{Item: ImportSourceItem{ID: "MLM13", Site: "MLM", UP: "MLMU13"}}},
			})
		}},
		{"site Item ownership", func(source *ImportSource) {
			source.Variants[0].Aliases[0].Item.ID, source.Variants[1].Aliases[0].Item.ID = "MLM12", "MLB11"
			source.Variants[0].Aliases = append(source.Variants[0].Aliases,
				ImportSourceAlias{Item: ImportSourceItem{ID: "MLB12", Site: "MLB", UP: "MLBU13"}})
		}},
		{"site UP ownership", func(source *ImportSource) {
			source.Variants[0].Aliases = append(source.Variants[0].Aliases,
				ImportSourceAlias{Item: ImportSourceItem{ID: "MLB13", Site: "MLB", UP: "MLBU12"}})
			source.Variants[1].Aliases[0].Item.UP = "MLBU14"
		}},
		{"CBT parent ownership", func(source *ImportSource) {
			source.Variants[0].Parents = append(source.Variants[0].Parents, ImportSourceItem{ID: "CBT13", Site: "CBT", Seller: json.Number(merchant)})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := wb06UPSource(owner, merchant, "500")
			historical := wb06UPSource(owner, merchant, "500")
			historical.Migration = wb06CompletedMigration("CBT90")
			tc.change(&historical)
			if tc.name == "CBT parent ownership" {
				current.Variants[1].Parents = append(current.Variants[1].Parents, ImportSourceItem{ID: "CBT13", Site: "CBT", Seller: json.Number(merchant)})
			}
			if _, err := importSourceClaims(historical); err != nil || !importMigrationMatches(current, historical.Migration) {
				t.Fatalf("invalid test fixture: %v", err)
			}
			checks["CBT90"] = importLegacyCheck{migrated: &historical}
			if result, err := s.commitImportIdentity(ctx, owner, store, current, checks, create); !errors.Is(err, ErrImportHistoryRequired) || result.productID != "" {
				t.Fatalf("inconsistent Family accepted: %+v %v", result, err)
			}
		})
	}
	checks["CBT90"] = importLegacyCheck{migrated: &migrated}
	contradictory := wb06UPSource(owner, merchant, "500")
	contradictory.Migration = wb06CompletedMigration("CBT90")
	contradictory.Migration.Variants[0].Variation, contradictory.Migration.Variants[1].Variation =
		contradictory.Migration.Variants[1].Variation, contradictory.Migration.Variants[0].Variation
	if result, err := s.commitImportIdentity(ctx, owner, store, contradictory, checks, create); !errors.Is(err, ErrImportHistoryRequired) || result.productID != "" {
		t.Fatalf("contradictory migration accepted: %+v %v", result, err)
	}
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

func TestWB06ImportSourceClaimsRejectsDuplicateSitelessUP(t *testing.T) {
	source := wb06UPSource("7e880000-0000-4000-8000-000000000185", "123456", "500")
	source.Variants[1].UP.ID = source.Variants[0].UP.ID
	if _, err := importSourceClaims(source); !errors.Is(err, ErrImportIdentityConflict) {
		t.Fatalf("two variants sharing one Siteless UP ID were accepted: %v", err)
	}
}

func TestWB06AliasOnlyMatchDoesNotReuseProduct(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(c, `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, owner); err != nil {
			t.Errorf("WB-06 alias-only fixture cleanup: %v", err)
		}
	})

	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections
 SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	var existing string
	if err := db.QueryRow(ctx, `INSERT INTO app.own_products
 (owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($1::uuid,'mercadolibre','MLM','https://example.invalid/alias-only','source','existing')
 RETURNING id::text`, owner).Scan(&existing); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_import_identities
 (owner_user_id,merchant_id,identity_kind,identity_value,own_product_id)
 VALUES ($1::uuid,$2,'site_item','MLM90',$3::uuid)`, owner, merchant, existing); err != nil {
		t.Fatal(err)
	}

	var factoryCalls atomic.Int32
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		factoryCalls.Add(1)
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLM','https://example.invalid/new','source','new')`, owner, id)
		return err
	}
	source := wb06LegacySource(owner, merchant, "CBT90", "MLM90")
	if result, err := s.commitImportIdentity(ctx, owner, store, source, nil, create); !errors.Is(err, ErrImportIdentityConflict) || result.productID != "" {
		t.Fatalf("alias-only match reused a product without canonical or migration evidence: %+v %v", result, err)
	}
	var products, canonicalClaims int
	if err := db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid),
 (SELECT count(*) FROM app.meli_import_identities WHERE owner_user_id=$1::uuid
  AND merchant_id=$2 AND identity_kind='legacy' AND identity_value='CBT90')`, owner, merchant).Scan(&products, &canonicalClaims); err != nil {
		t.Fatal(err)
	}
	if products != 1 || canonicalClaims != 0 || factoryCalls.Load() != 0 {
		t.Fatalf("alias-only conflict partially wrote state: products=%d canonicalClaims=%d factoryCalls=%d",
			products, canonicalClaims, factoryCalls.Load())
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
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLM','https://example.invalid/source','source','rollback')`, owner, id)
		if err != nil {
			return err
		}
		return fail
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

	newProduct := func(ctx context.Context, tx pgx.Tx, id string) error {
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLM','https://example.invalid/source','source','new')`, owner, id)
		return err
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
	// A factory ignoring the reserved ID and trying to reuse an existing
	// product must fail and roll back even its attempted edits.
	reuse := func(ctx context.Context, tx pgx.Tx, _ string) error {
		_, err := tx.Exec(ctx, `UPDATE app.own_products SET title='must roll back' WHERE id=$1::uuid`, first.productID)
		return err
	}
	if got, err := s.commitImportIdentity(ctx, owner, otherStore, secondSource, nil, reuse); !errors.Is(err, ErrImportIdentityConflict) || got.productID != "" {
		t.Fatalf("factory reused old product: %+v %v", got, err)
	}
	var title string
	if err := db.QueryRow(ctx, `SELECT title FROM app.own_products WHERE id=$1::uuid`, first.productID).Scan(&title); err != nil || title != "new" {
		t.Fatalf("failed factory modified old product: %q %v", title, err)
	}
	// Inject a conflicting claim after the new product INSERT. This is a
	// fault-injection factory, not the normal creation path.
	conflictingFactory := func(ctx context.Context, tx pgx.Tx, id string) error {
		if err := newProduct(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO app.meli_import_identities
 (owner_user_id,merchant_id,identity_kind,identity_value,own_product_id)
 VALUES ($1::uuid,$2,'legacy','CBT90',$3::uuid)`, owner, otherMerchant, first.productID)
		return err
	}
	if got, err := s.commitImportIdentity(ctx, owner, otherStore, secondSource, nil, conflictingFactory); !errors.Is(err, ErrImportIdentityConflict) || got.productID != "" {
		t.Fatalf("conflicting claim did not abort: %+v %v", got, err)
	}
	var products, foreignClaims int
	if err := db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid),
 (SELECT count(*) FROM app.meli_import_identities WHERE owner_user_id=$1::uuid AND merchant_id=$2)`, owner, otherMerchant).Scan(&products, &foreignClaims); err != nil || products != 1 || foreignClaims != 0 {
		t.Fatalf("failed claim leaked product or identities: %d %d %v", products, foreignClaims, err)
	}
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

func TestWB06ImportIdentityUPFirstThenHistoricalEntry(t *testing.T) {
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
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLM','https://example.invalid/source','source','original')`, owner, id)
		return err
	}
	up := wb06UPSource(owner, merchant, "500")
	first, err := s.commitImportIdentity(ctx, owner, store, up, nil, create)
	if err != nil || !first.created {
		t.Fatalf("UP first: %+v %v", first, err)
	}
	historical := wb06UPSource(owner, merchant, "500")
	historical.Migration = wb06CompletedMigration("CBT90")
	// A nil factory proves the second import can only reuse the first.
	repeat, err := s.commitImportIdentity(ctx, owner, store, historical, nil, nil)
	if err != nil || repeat.created || repeat.productID != first.productID {
		t.Fatalf("historical entry after UP: %+v %v", repeat, err)
	}
	var products, proofs int
	if err := db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid),
 (SELECT count(*) FROM app.meli_import_identities WHERE owner_user_id=$1::uuid AND merchant_id=$2
 AND own_product_id=$3::uuid AND identity_kind='legacy' AND identity_value='CBT90' AND migration_evidence IS NOT NULL)`,
		owner, merchant, first.productID).Scan(&products, &proofs); err != nil || products != 1 || proofs != 1 {
		t.Fatalf("reverse import proof: products=%d proofs=%d err=%v", products, proofs, err)
	}
}

func TestWB06FamilyEvidenceAcrossHistoricalReads(t *testing.T) {
	known := map[[2]string]string{
		{"siteless", "U1"}:     "U1",
		{"siteless", "U2"}:     "U2",
		{"site_item", "MLM11"}: "U1",
	}
	first := []importIdentityClaim{
		{"siteless", "U2", "U2"},
		{"siteless", "U1", "U1"},
		{"site_item", "MLB12", "U1"},
	}
	if !mergeImportFamilyEvidence(known, first) {
		t.Fatal("matching membership with a new authorized alias rejected")
	}
	second := []importIdentityClaim{
		{"siteless", "U1", "U1"},
		{"siteless", "U2", "U2"},
		{"site_item", "MLB12", "U2"},
	}
	if mergeImportFamilyEvidence(known, second) {
		t.Fatal("contradiction between historical reads accepted")
	}
	if known[[2]string{"site_item", "MLB12"}] != "U1" {
		t.Fatal("rejected evidence modified accepted alias ownership")
	}
	if mergeImportFamilyEvidence(known, first[:1]) {
		t.Fatal("incomplete Siteless membership accepted")
	}
}

func TestWB06HistoricalAliasOwnedByAnotherProductIsRejected(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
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
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLM',$3,'source','legacy')`, owner, id, "https://example.invalid/"+id)
		return err
	}
	first, err := s.commitImportIdentity(ctx, owner, store,
		wb06LegacySource(owner, merchant, "CBT90", "MLM90"), nil, create)
	if err != nil || !first.created {
		t.Fatalf("first Legacy product: %+v %v", first, err)
	}
	second, err := s.commitImportIdentity(ctx, owner, store,
		wb06LegacySource(owner, merchant, "CBT92", "MLM99"), nil, create)
	if err != nil || !second.created || second.productID == first.productID {
		t.Fatalf("second Legacy product: %+v %v", second, err)
	}

	current := wb06UPSource(owner, merchant, "500")
	historical := wb06UPSource(owner, merchant, "500")
	// MLM99 is absent from the current Family response but appears in the
	// completed-migration historical read, mapped to U1.
	historical.Variants[0].Aliases = append(historical.Variants[0].Aliases,
		ImportSourceAlias{Item: ImportSourceItem{ID: "MLM99", Site: "MLM", UP: "MLMU99"}})
	historical.Migration = wb06CompletedMigration("CBT90")
	checks := map[string]importLegacyCheck{
		"CBT90": {migrated: &historical},
		"CBT92": {notStarted: true},
	}
	if result, err := s.commitImportIdentity(ctx, owner, store, current, checks, create); !errors.Is(err, ErrImportIdentityConflict) || result.productID != "" {
		t.Fatalf("historical alias owned by another OwnProduct was not rejected: %+v %v", result, err)
	}
	var products, familyClaims int
	if err := db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid),
 (SELECT count(*) FROM app.meli_import_identities WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND identity_kind='family')`,
		owner, merchant).Scan(&products, &familyClaims); err != nil || products != 2 || familyClaims != 0 {
		t.Fatalf("conflicting historical alias caused partial write: products=%d familyClaims=%d err=%v", products, familyClaims, err)
	}
}

func TestWB06HistoricalEvidenceTraversalOrderIsStable(t *testing.T) {
	base := map[[2]string]string{
		{"family", "500"}:       "",
		{"siteless", "U1"}:      "U1",
		{"siteless", "U2"}:      "U2",
		{"cbt_parent", "CBT11"}: "U1",
		{"cbt_parent", "CBT12"}: "U2",
		{"site_item", "MLM11"}:  "U1",
		{"site_up", "MLMU11"}:   "U1",
		{"site_item", "MLB12"}:  "U2",
		{"site_up", "MLBU12"}:   "U2",
	}
	readA := []importIdentityClaim{
		{"family", "500", ""},
		{"siteless", "U1", "U1"},
		{"siteless", "U2", "U2"},
		{"cbt_parent", "CBT11", "U1"},
		{"cbt_parent", "CBT12", "U2"},
		{"site_item", "MLM11", "U1"},
		{"site_up", "MLMU11", "U1"},
		{"site_item", "MLB12", "U2"},
		{"site_up", "MLBU12", "U2"},
		{"site_item", "MLM21", "U1"},
		{"site_up", "MLMU21", "U1"},
	}
	readB := []importIdentityClaim{
		{"family", "500", ""},
		{"siteless", "U1", "U1"},
		{"siteless", "U2", "U2"},
		{"cbt_parent", "CBT11", "U1"},
		{"cbt_parent", "CBT12", "U2"},
		{"site_item", "MLM11", "U1"},
		{"site_up", "MLMU11", "U1"},
		{"site_item", "MLB12", "U2"},
		{"site_up", "MLBU12", "U2"},
		{"site_item", "MLB22", "U2"},
		{"site_up", "MLBU22", "U2"},
	}
	build := func(first, second []importIdentityClaim) ([]importIdentityClaim, bool) {
		known := make(map[[2]string]string, len(base))
		for key, value := range base {
			known[key] = value
		}
		ok := mergeImportFamilyEvidence(known, first) && mergeImportFamilyEvidence(known, second)
		return importIdentityClaimsFromMap(known), ok
	}
	forward, forwardOK := build(readA, readB)
	reverse, reverseOK := build(readB, readA)
	if !forwardOK || !reverseOK {
		t.Fatalf("nonconflicting historical evidence rejected: forward=%v reverse=%v", forwardOK, reverseOK)
	}
	if !reflect.DeepEqual(forward, reverse) {
		t.Fatalf("historical traversal order changed final identities:\nforward=%+v\nreverse=%+v", forward, reverse)
	}

	conflictingA := append(append([]importIdentityClaim(nil), readA...), importIdentityClaim{"site_item", "MLM99", "U1"})
	conflictingB := append(append([]importIdentityClaim(nil), readB...), importIdentityClaim{"site_item", "MLM99", "U2"})
	_, conflictForward := build(conflictingA, conflictingB)
	_, conflictReverse := build(conflictingB, conflictingA)
	if conflictForward || conflictReverse {
		t.Fatalf("conflicting alias ownership depended on traversal order: forward=%v reverse=%v", conflictForward, conflictReverse)
	}
}

func TestWB06OtherFamilyHistoricalOverlapIsTraversalOrderIndependent(t *testing.T) {
	base := map[[2]string]string{
		{"family", "500"}:       "",
		{"siteless", "U1"}:      "U1",
		{"siteless", "U2"}:      "U2",
		{"cbt_parent", "CBT11"}: "U1",
		{"cbt_parent", "CBT12"}: "U2",
		{"site_item", "MLM11"}:  "U1",
		{"site_up", "MLMU11"}:   "U1",
		{"site_item", "MLB12"}:  "U2",
		{"site_up", "MLBU12"}:   "U2",
	}
	sameFamilyHistorical := []importIdentityClaim{
		{"family", "500", ""},
		{"siteless", "U1", "U1"},
		{"siteless", "U2", "U2"},
		{"cbt_parent", "CBT11", "U1"},
		{"cbt_parent", "CBT12", "U2"},
		{"site_item", "MLM99", "U1"},
	}
	otherFamily := map[string]map[[2]string]string{
		"501": {
			{"family", "501"}:       "",
			{"siteless", "U3"}:      "U3",
			{"siteless", "U4"}:      "U4",
			{"cbt_parent", "CBT31"}: "U3",
			{"cbt_parent", "CBT32"}: "U4",
			{"site_item", "MLM99"}:  "U3",
		},
	}
	build := func(sameFirst bool) bool {
		known := make(map[[2]string]string, len(base))
		for key, value := range base {
			known[key] = value
		}
		foreign := make(map[string]map[[2]string]string)
		if sameFirst {
			if !mergeImportFamilyEvidence(known, sameFamilyHistorical) {
				t.Fatal("same-Family historical evidence rejected")
			}
			foreign["501"] = otherFamily["501"]
		} else {
			foreign["501"] = otherFamily["501"]
			if !mergeImportFamilyEvidence(known, sameFamilyHistorical) {
				t.Fatal("same-Family historical evidence rejected")
			}
		}
		return importOtherFamilyEvidenceConflicts(known, foreign)
	}
	if !build(true) || !build(false) {
		t.Fatal("cross-Family alias conflict depended on historical read order")
	}
}
