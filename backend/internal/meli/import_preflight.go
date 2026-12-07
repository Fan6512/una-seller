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
	batch                   bool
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
	return s.prepareImportIdentityMode(ctx, owner, store, scope, itemID, false)
}

// Internal batch-only entry: the original two-minute observation lifetime,
// 90-second deadline, 16-MiB aggregate response limit and request gate remain.
func (s *Service) prepareImportIdentityBatch(ctx context.Context, owner, store string, scope ListingScope, itemID string) (*importPreflight, error) {
	return s.prepareImportIdentityMode(ctx, owner, store, scope, itemID, true)
}

func (s *Service) prepareImportIdentityMode(ctx context.Context, owner, store string, scope ListingScope, itemID string, batch bool) (*importPreflight, error) {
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
	maxCalls := maxImportSourceCalls
	if batch {
		maxCalls = maxImportBatchCalls
	}
	get := s.importSourceGetterBudget(ctx, auth.AccessToken, maxCalls)
	var source ImportSource
	var checks map[string]importLegacyCheck
	for attempt := 0; attempt < 2; attempt++ {
		source, checks, err = s.readImportPreflightRoundMode(ctx, owner, row.sellerID, auth.Markets, scope, child, itemID, get, batch)
		if !errors.Is(err, errImportSnapshotMismatch) {
			break
		}
		// The complete current reads disagreed. Retry the entire read once
		// using the same deadline, rate gate and total GET/byte budget.
	}
	if err != nil {
		return nil, err
	}
	digest, err := importEvidenceHash(source, checks)
	if err != nil {
		return nil, err
	}
	p := &importPreflight{
		owner: owner, store: store, started: started, expires: *row.expires,
		accessHash: sha256.Sum256(row.accessCipher), marketsHash: sha256.Sum256(row.marketsJSON),
		source: source, checks: checks, evidenceHash: digest, batch: batch,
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

func (s *Service) readImportPreflightRound(ctx context.Context, owner, merchant string, markets []Marketplace, scope ListingScope, child, itemID string, get importGetter) (ImportSource, map[string]importLegacyCheck, error) {
	return s.readImportPreflightRoundMode(ctx, owner, merchant, markets, scope, child, itemID, get, false)
}

// Bound individual selected/legacy reads as well as the aggregate batch.
// All calls still use the same transport, pacing, bytes and deadline.
func limitImportGetter(get importGetter, maxCalls int) importGetter {
	calls := 0
	return func(path string, target any) error {
		if calls >= maxCalls {
			return ErrImportSourceBudgetExceeded
		}
		calls++
		return get(path, target)
	}
}

func (s *Service) readImportPreflightRoundMode(ctx context.Context, owner, merchant string, markets []Marketplace, scope ListingScope, child, itemID string, get importGetter, batch bool) (ImportSource, map[string]importLegacyCheck, error) {
	source, err := readImportSource(owner, merchant, markets, scope, child, itemID, limitImportGetter(get, maxImportSourceCalls))
	if err != nil {
		return ImportSource{}, nil, err
	}
	checks := make(map[string]importLegacyCheck)
	var roots []string
	if source.Key.Model == "up" {
		if batch {
			roots, err = unresolvedImportRootsBatch(ctx, s.db, owner, merchant)
		} else {
			roots, err = unresolvedImportRoots(ctx, s.db, owner, merchant)
		}
		if err != nil {
			return ImportSource{}, nil, err
		}
		// Distinguish exhaustion during historical reconciliation from a
		// selected source that itself cannot fit the synchronous budget.
		historyGet := func(path string, target any) error {
			err := get(path, target)
			if errors.Is(err, ErrImportSourceBudgetExceeded) {
				return ErrImportHistoryBatchRequired
			}
			return err
		}
		for _, root := range roots {
			rootGet := limitImportGetter(historyGet, maxImportSourceCalls)
			var parent ImportSourceItem
			if err := rootGet("/marketplace/items/"+root+"?include_attributes=all", &parent); err != nil {
				return ImportSource{}, nil, err
			}
			if parent.ID != root || parent.Site != "CBT" || parent.Seller.String() != merchant {
				return ImportSource{}, nil, ErrListingIdentity
			}
			migration, err := readImportMigration(parent, rootGet)
			if err != nil {
				return ImportSource{}, nil, err
			}
			if migration == nil {
				if importUPHint(parent) {
					return ImportSource{}, nil, ErrImportMigrationPending
				}
				checks[root] = importLegacyCheck{notStarted: true}
				continue
			}
			migrated, err := resolveMigratedImport(owner, merchant, markets, scope, *migration, rootGet)
			if err != nil {
				return ImportSource{}, nil, err
			}
			checks[root] = importLegacyCheck{migrated: &migrated}
		}
	}
	claims, err := importSourceClaims(source)
	if err != nil {
		return ImportSource{}, nil, err
	}
	if _, _, err := reconcileImportClaims(source, checks, roots, claims); err != nil {
		return ImportSource{}, nil, err
	}
	return source, checks, nil
}

// No public route or actual product factory is connected here. Call only
// after conversion and independent image readiness are implemented.
func (s *Service) commitPreparedImportIdentity(ctx context.Context, p *importPreflight,
	create func(context.Context, pgx.Tx, string) error,
) (importIdentityResult, error) {
	if p == nil {
		return importIdentityResult{}, ErrImportHistoryRequired
	}
	return s.commitImportIdentityMode(ctx, p.owner, p.store, p.source, p.checks, create, func(row tokenSnapshot) error {
		return p.verify(row, time.Now())
	}, p.batch)
}
