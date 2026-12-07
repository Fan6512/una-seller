package meli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const importObservationLifetime = 2 * time.Minute

var ErrImportEvidenceExpired = errors.New("import evidence expired; reread source and history")

// Internal, short-lived observation, not a client token or persistent job.
// Only a complete GET-only preflight constructs it in production. Store
// hashes of the authorization snapshot rather than credentials.
type importPreflight struct {
	owner, store            string
	started, expires        time.Time
	accessHash, marketsHash [32]byte
	source                  ImportSource
	checks                  map[string]importLegacyCheck
	evidenceHash            [32]byte
}

func importEvidenceHash(source ImportSource, checks map[string]importLegacyCheck) ([32]byte, error) {
	type history struct {
		NotStarted bool
		Migrated   *ImportSource
	}
	h := make(map[string]history, len(checks))
	for root, check := range checks {
		h[root] = history{check.notStarted, check.migrated}
	}
	raw, err := json.Marshal(struct {
		Source ImportSource
		Checks map[string]history
	}{source, h})
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

func importSourceAuthorized(source ImportSource, owner, merchant string, markets []Marketplace) bool {
	if source.Key.Owner != owner || source.Key.Merchant != merchant {
		return false
	}
	if _, err := importSourceClaims(source); err != nil {
		return false
	}
	authorized := func(aliases []ImportSourceAlias) bool {
		for _, alias := range aliases {
			item := alias.Item
			if item.Logistic == "" || !sellerID.MatchString(item.Seller.String()) {
				return false
			}
			count := 0
			for _, market := range markets {
				if market.SiteID == item.Site && market.LogisticType == item.Logistic {
					if market.UserID.String() != item.Seller.String() {
						return false
					}
					count++
				}
			}
			if count != 1 {
				return false
			}
		}
		return true
	}
	if source.Key.Model == "legacy" {
		return authorized(source.Aliases)
	}
	for _, variant := range source.Variants {
		if !authorized(variant.Aliases) {
			return false
		}
	}
	return true
}

func (p *importPreflight) verify(row tokenSnapshot, now time.Time) error {
	if p == nil || p.started.IsZero() || now.Before(p.started) || now.Sub(p.started) >= importObservationLifetime ||
		!p.expires.After(now) {
		return ErrImportEvidenceExpired
	}
	if row.status != "connected" || row.marketsStatus != "verified" || row.sellerID != p.source.Key.Merchant ||
		row.expires == nil || !row.expires.Equal(p.expires) || !row.expires.After(now) ||
		sha256.Sum256(row.accessCipher) != p.accessHash || sha256.Sum256(row.marketsJSON) != p.marketsHash {
		return ErrListingAuthorizationChanged
	}
	digest, err := importEvidenceHash(p.source, p.checks)
	if err != nil || digest != p.evidenceHash {
		return ErrImportHistoryRequired
	}
	var markets []Marketplace
	if err := json.Unmarshal(row.marketsJSON, &markets); err != nil {
		return ErrListingAuthorizationChanged
	}
	if !importSourceAuthorized(p.source, p.owner, row.sellerID, markets) {
		return ErrSiteNotAuthorized
	}
	for _, check := range p.checks {
		if check.notStarted == (check.migrated != nil) {
			return ErrImportHistoryRequired
		}
		if check.migrated != nil && !importSourceAuthorized(*check.migrated, p.owner, row.sellerID, markets) {
			return ErrSiteNotAuthorized
		}
	}
	return nil
}

// Collect official current and historical evidence under the same verified
// authorization snapshot, one total 90-second / 200-GET / 16-MiB budget.
// Never hold a database transaction across remote calls. A missing root,
// incomplete migration, or budget exhaustion returns no writable candidate.
func (s *Service) prepareImportIdentity(ctx context.Context, owner, store string, scope ListingScope, itemID string) (*importPreflight, error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	row, child, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return nil, err
	}
	if scope.Site == "CBT" || scope.Logistic == "" || row.marketsStatus != "verified" {
		return nil, ErrSiteNotAuthorized
	}
	if row.expires == nil || !row.expires.After(started.Add(importObservationLifetime)) {
		return nil, ErrListingTokenExpired
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return nil, err
	}
	get := s.importSourceGetter(ctx, auth.AccessToken)
	source, err := readImportSource(owner, row.sellerID, auth.Markets, scope, child, itemID, get)
	if err != nil {
		return nil, err
	}
	checks := make(map[string]importLegacyCheck)
	if source.Key.Model == "up" {
		roots, err := unresolvedImportRoots(ctx, s.db, owner, row.sellerID)
		if err != nil {
			return nil, err
		}
		for _, root := range roots {
			var parent ImportSourceItem
			if err := get("/marketplace/items/"+root+"?include_attributes=all", &parent); err != nil {
				return nil, err
			}
			if parent.ID != root || parent.Site != "CBT" || parent.Seller.String() != row.sellerID {
				return nil, ErrListingIdentity
			}
			migration, err := readImportMigration(parent, get)
			if err != nil {
				return nil, err
			}
			if migration == nil {
				if importUPHint(parent) {
					return nil, ErrImportMigrationPending
				}
				checks[root] = importLegacyCheck{notStarted: true}
				continue
			}
			migrated, err := resolveMigratedImport(owner, row.sellerID, auth.Markets, scope, *migration, get)
			if err != nil {
				return nil, err
			}
			checks[root] = importLegacyCheck{migrated: &migrated}
		}
	}
	digest, err := importEvidenceHash(source, checks)
	if err != nil {
		return nil, err
	}
	p := &importPreflight{
		owner: owner, store: store, started: started, expires: *row.expires,
		accessHash: sha256.Sum256(row.accessCipher), marketsHash: sha256.Sum256(row.marketsJSON),
		source: source, checks: checks, evidenceHash: digest,
	}
	current, currentChild, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return nil, err
	}
	if currentChild != child {
		return nil, ErrListingAuthorizationChanged
	}
	if err := p.verify(current, time.Now()); err != nil {
		return nil, err
	}
	return p, nil
}

// No public route or actual product factory is connected here. Call only
// after conversion and independent image readiness are implemented.
func (s *Service) commitPreparedImportIdentity(ctx context.Context, p *importPreflight,
	create func(context.Context, pgx.Tx, string) error,
) (importIdentityResult, error) {
	if p == nil {
		return importIdentityResult{}, ErrImportHistoryRequired
	}
	return s.commitImportIdentityChecked(ctx, p.owner, p.store, p.source, p.checks, create, func(row tokenSnapshot) error {
		return p.verify(row, time.Now())
	})
}
