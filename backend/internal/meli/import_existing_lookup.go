package meli

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// A read-only lookup is distinct from an import. A known canonical key can
// return the existing product without proving absence of other legacy roots.
// It cannot create a product, add aliases, reconcile identity, or authorize
// any later write. All unknown/conflicting cases retain the full proof gate.
func (s *Service) lookupExistingImportProduct(ctx context.Context, owner, store string, scope ListingScope, itemID string) (string, error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	row, child, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return "", err
	}
	if scope.Site == "CBT" || scope.Logistic == "" || row.marketsStatus != "verified" {
		return "", ErrSiteNotAuthorized
	}
	if row.expires == nil || !row.expires.After(started.Add(importObservationLifetime)) {
		return "", ErrListingTokenExpired
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return "", err
	}
	source, err := readImportSource(owner, row.sellerID, auth.Markets, scope, child, itemID, s.importSourceGetter(ctx, auth.AccessToken))
	if err != nil {
		return "", err
	}
	digest, err := importEvidenceHash(source, nil)
	if err != nil {
		return "", err
	}
	p := &importPreflight{
		owner: owner, store: store, started: started, expires: *row.expires,
		accessHash: sha256.Sum256(row.accessCipher), marketsHash: sha256.Sum256(row.marketsJSON),
		source: source, evidenceHash: digest,
	}
	return s.lookupSealedImportProduct(ctx, p)
}

func (s *Service) lookupSealedImportProduct(ctx context.Context, p *importPreflight) (string, error) {
	if p == nil {
		return "", ErrImportHistoryRequired
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var row tokenSnapshot
	err = tx.QueryRow(ctx, `SELECT seller_id,status,access_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status
 FROM app.meli_store_connections WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR SHARE`,
		p.store, p.owner).Scan(&row.sellerID, &row.status, &row.accessCipher, &row.expires, &row.marketsJSON, &row.marketsStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrStoreNotFound
	}
	if err != nil {
		return "", err
	}
	if err := p.verify(row, time.Now()); err != nil {
		return "", err
	}
	kind := "legacy"
	if p.source.Key.Model == "up" {
		kind = "family"
	}
	var product string
	err = tx.QueryRow(ctx, `SELECT l.own_product_id::text FROM app.meli_import_identities l
 JOIN app.own_products p ON p.id=l.own_product_id AND p.owner_user_id=l.owner_user_id
 WHERE l.owner_user_id=$1::uuid AND l.merchant_id=$2 AND l.identity_kind=$3 AND l.identity_value=$4
 FOR KEY SHARE OF p`, p.owner, row.sellerID, kind, p.source.Key.ID).Scan(&product)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrImportHistoryRequired
	}
	if err != nil {
		return "", err
	}
	// An already recorded competing Legacy claim for this Family is
	// material even though this path is read-only. Do not hide known conflicts.
	if kind == "family" {
		var conflict bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_import_root_checks
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND family_id=$3 AND state='conflict')`,
			p.owner, row.sellerID, p.source.Key.ID).Scan(&conflict)
		if err != nil {
			return "", err
		}
		if conflict {
			return "", ErrImportIdentityConflict
		}
	}
	claims, err := importSourceClaims(p.source)
	if err != nil {
		return "", err
	}
	claims, _, err = reconcileImportClaims(p.source, nil, nil, claims)
	if err != nil {
		return "", err
	}
	for _, claim := range claims {
		var mismatch bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_import_identities
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND identity_value=$4
 AND ((identity_kind=$3 AND (own_product_id<>$5::uuid OR siteless_up_id<>$6))
 OR ($3='legacy' AND identity_kind='cbt_parent') OR ($3='cbt_parent' AND identity_kind='legacy')))`,
			p.owner, row.sellerID, claim.kind, claim.value, product, claim.up).Scan(&mismatch)
		if err != nil {
			return "", err
		}
		if mismatch {
			return "", ErrImportIdentityConflict
		}
	}
	if err := p.verify(row, time.Now()); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return product, nil
}
