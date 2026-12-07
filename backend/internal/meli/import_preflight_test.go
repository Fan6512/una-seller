package meli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestWB06PreparedAuthorizationEvidence(t *testing.T) {
	now := time.Now()
	expiry := now.Add(time.Hour)
	owner := "7e880000-0000-4000-8000-000000000185"
	row := tokenSnapshot{
		sellerID: "123456", status: "connected", marketsStatus: "verified",
		accessCipher: []byte("synthetic ciphertext"), expires: &expiry,
		marketsJSON: []byte(`[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]`),
	}
	source := wb06LegacySource(owner, row.sellerID, "CBT90", "MLB90")
	source.Aliases[0].Item.Seller = json.Number("987654")
	source.Aliases[0].Item.Logistic = "remote"
	p := importPreflight{
		owner: owner, started: now, expires: expiry, source: source,
		accessHash: sha256.Sum256(row.accessCipher), marketsHash: sha256.Sum256(row.marketsJSON),
	}
	seal := func(p *importPreflight) {
		t.Helper()
		var err error
		p.evidenceHash, err = importEvidenceHash(p.source, p.checks)
		if err != nil {
			t.Fatal(err)
		}
	}
	seal(&p)
	if err := p.verify(row, now); err != nil {
		t.Fatal(err)
	}
	if err := p.verify(row, now.Add(importObservationLifetime)); !errors.Is(err, ErrImportEvidenceExpired) {
		t.Fatalf("expired evidence: %v", err)
	}
	changed := row
	changed.accessCipher = []byte("rotated")
	if err := p.verify(changed, now); !errors.Is(err, ErrListingAuthorizationChanged) {
		t.Fatalf("rotated credentials accepted: %v", err)
	}
	changed = row
	changed.marketsJSON = []byte("[]")
	if err := p.verify(changed, now); !errors.Is(err, ErrListingAuthorizationChanged) {
		t.Fatalf("removed marketplace accepted: %v", err)
	}
	p.source.Aliases[0].Item.Seller = "999999"
	if err := p.verify(row, now); !errors.Is(err, ErrImportHistoryRequired) {
		t.Fatalf("mutated evidence accepted: %v", err)
	}
	seal(&p)
	if err := p.verify(row, now); !errors.Is(err, ErrSiteNotAuthorized) {
		t.Fatalf("foreign child seller accepted: %v", err)
	}
}

func TestWB06PreparedCommitRechecksAuthorization(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(c, `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, owner); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	row, err := s.snapshot(ctx, owner, store)
	if err != nil {
		t.Fatal(err)
	}
	source := wb06LegacySource(owner, row.sellerID, "CBT90", "MLB90")
	source.Aliases[0].Item.Seller = "987654"
	source.Aliases[0].Item.Logistic = "remote"
	digest, err := importEvidenceHash(source, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &importPreflight{
		owner: owner, store: store, started: time.Now(), expires: *row.expires,
		accessHash: sha256.Sum256(row.accessCipher), marketsHash: sha256.Sum256(row.marketsJSON),
		source: source, evidenceHash: digest,
	}
	calls := 0
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		calls++
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLB','https://example.invalid/prepared','source','import')`, owner, id)
		return err
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces='[]'::jsonb WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := s.commitPreparedImportIdentity(ctx, p, create); !errors.Is(err, ErrListingAuthorizationChanged) || calls != 0 {
		t.Fatalf("changed authorization wrote product: %v calls=%d", err, calls)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=$2::jsonb WHERE id=$1::uuid`, store, string(row.marketsJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status='reauth_required' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := s.commitPreparedImportIdentity(ctx, p, create); !errors.Is(err, ErrListingAuthorizationChanged) || calls != 0 {
		t.Fatalf("reauth-required store wrote product: %v calls=%d", err, calls)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status='connected' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	result, err := s.commitPreparedImportIdentity(ctx, p, create)
	if err != nil || !result.created || calls != 1 {
		t.Fatalf("verified candidate failed: %+v %v calls=%d", result, err, calls)
	}
}

func TestWB06NormalizeOnlyCBTRootConflict(t *testing.T) {
	root := &pgconn.PgError{Code: "23505", SchemaName: "app", TableName: "meli_import_identities", ConstraintName: "meli_import_cbt_root_idx"}
	if !errors.Is(normalizeImportClaimError(fmt.Errorf("wrapped: %w", root)), ErrImportIdentityConflict) {
		t.Fatal("CBT root conflict not normalized")
	}
	other := &pgconn.PgError{Code: "23505", SchemaName: "app", TableName: "meli_import_identities", ConstraintName: "meli_import_one_family_idx"}
	if normalizeImportClaimError(other) != other {
		t.Fatal("unrelated unique violation swallowed")
	}
}

func TestWB06CBTRootUniqueViolationRollsBack(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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
	// Compliant writers serialize on the same store row. Inject the opposing
	// kind after precheck in the factory to exercise the real DB backstop.
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		if _, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLM','https://example.invalid/conflict','source','import')`, owner, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO app.meli_import_identities
 (owner_user_id,merchant_id,identity_kind,identity_value,own_product_id,siteless_up_id)
 VALUES ($1::uuid,$2,'cbt_parent','CBT90',$3::uuid,'U1')`, owner, merchant, id)
		return err
	}
	_, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, "CBT90", "MLM90"), nil, create)
	if !errors.Is(err, ErrImportIdentityConflict) {
		t.Fatalf("expected normalized root conflict: %v", err)
	}
	for _, table := range []string{"app.own_products", "app.meli_import_identities"} {
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE owner_user_id=$1::uuid", owner).Scan(&n); err != nil || n != 0 {
			t.Fatalf("partial write in %s: %d %v", table, n, err)
		}
	}
}
