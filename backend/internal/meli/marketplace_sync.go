package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrCBTMarketplaceAdditions = errors.New("CBT marketplace mapping has new sites; synchronize sites first")
	ErrCBTMarketplaceMismatch  = errors.New("CBT marketplace mapping is not a verified additive change")
	ErrCBTMarketplaceUnknown   = errors.New("CBT marketplace synchronization commit not confirmed")
)

type cbtMarketplaceEntry struct {
	Marketplace
	BusinessModel string `json:"business_model"`
	PricingModel  string `json:"pricing_model"`
	UserProduct   *bool  `json:"user_product"`
}

type cbtMarketplaceMapping struct {
	existingSites []PublicationSiteEvidence
	additions     []Marketplace
}

var (
	marketplaceSitePattern     = regexp.MustCompile(`^[A-Z]{3,8}$`)
	marketplaceLogisticPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)
	marketplaceSellerPattern   = regexp.MustCompile(`^[1-9][0-9]{0,63}$`)
)

func validMarketplaceChild(m Marketplace, parent string) bool {
	child := m.UserID.String()
	return marketplaceSitePattern.MatchString(m.SiteID) && m.SiteID != "CBT" &&
		marketplaceLogisticPattern.MatchString(m.LogisticType) &&
		marketplaceSellerPattern.MatchString(child) && child != parent
}

// Validate every response row, including additions, before projecting or
// admitting anything. The historical subset must be preserved exactly.
func validateCBTMarketplaceMapping(auth AuthorizedStore, parent, site string, entries []cbtMarketplaceEntry) (cbtMarketplaceMapping, error) {
	mismatch := func() (cbtMarketplaceMapping, error) {
		return cbtMarketplaceMapping{}, cbtReadFailure{"CBT marketplace identity or mapping changed: verify store authorization", "identity_mismatch", 0}
	}
	if parent != auth.SellerID || site != "CBT" || !marketplaceSellerPattern.MatchString(parent) ||
		len(auth.Markets) == 0 || len(entries) < len(auth.Markets) || len(entries) > 32 {
		return mismatch()
	}
	expected := make(map[[2]string]string, len(auth.Markets))
	for _, m := range auth.Markets {
		key := [2]string{m.SiteID, m.LogisticType}
		if !validMarketplaceChild(m, parent) || expected[key] != "" {
			return mismatch()
		}
		expected[key] = m.UserID.String()
	}
	seen := make(map[[2]string]bool, len(entries))
	var result cbtMarketplaceMapping
	for _, entry := range entries {
		m := entry.Marketplace
		key := [2]string{m.SiteID, m.LogisticType}
		if !validMarketplaceChild(m, parent) || seen[key] {
			return mismatch()
		}
		seen[key] = true
		child, exists := expected[key]
		if !exists {
			result.additions = append(result.additions, m)
			continue
		}
		if child != m.UserID.String() {
			return mismatch()
		}
		delete(expected, key)
		result.existingSites = append(result.existingSites, PublicationSiteEvidence{
			SiteID: m.SiteID, LogisticType: m.LogisticType,
			BusinessModel:         publicationBusinessModel(entry.BusinessModel),
			OfficialBusinessModel: officialBusinessModel(entry.BusinessModel),
			PricingModel:          publicationPricingModel(entry.PricingModel),
			UserProduct:           publicationCapability(entry.UserProduct),
		})
	}
	if len(expected) != 0 {
		return mismatch()
	}
	return result, nil
}

func (s *Service) readCBTMarketplaceMapping(ctx context.Context, auth AuthorizedStore) (cbtMarketplaceMapping, error) {
	return s.readCBTMarketplaceMappingWithPermit(ctx, auth, s.checkStoreReadPermit)
}

func (s *Service) readCBTMarketplaceMappingWithPermit(ctx context.Context, auth AuthorizedStore, permit func(context.Context) error) (cbtMarketplaceMapping, error) {
	var response struct {
		UserID       json.Number           `json:"user_id"`
		SiteID       string                `json:"site_id"`
		Marketplaces []cbtMarketplaceEntry `json:"marketplaces"`
	}
	if err := s.readC0JSONWithPermit(ctx, "/marketplace/users/"+url.PathEscape(auth.SellerID), auth.AccessToken, &response, permit); err != nil {
		return cbtMarketplaceMapping{}, fmt.Errorf("CBT marketplace mapping: %w", err)
	}
	return validateCBTMarketplaceMapping(auth, response.UserID.String(), response.SiteID, response.Marketplaces)
}

// Sample the exact original authorization and shared read lease together
// at dispatch (and before returning a no-op). A completed permit admits one
// read; no transaction or connection remains held across provider I/O.
func (s *Service) verifyMarketplaceSyncReadScope(ctx context.Context, owner, storeID string, auth AuthorizedStore, expires *time.Time, lease string) error {
	var enabled, current bool
	err := s.db.QueryRow(ctx, `SELECT operations_enabled, COALESCE(
 seller_id=$3 AND status='connected' AND access_token_ciphertext=$4
 AND marketplaces_status='verified' AND marketplaces=$5::jsonb AND refresh_lock IS NULL
 AND access_token_expires_at=$6::timestamptz AND access_token_expires_at>clock_timestamp()
 AND EXISTS (SELECT 1 FROM app.meli_cbt_read_leases l WHERE l.store_id=c.id AND l.owner_user_id=c.owner_user_id
 AND l.lease_id=$7::uuid AND l.lease_until>clock_timestamp()),false)
 FROM app.meli_store_connections c WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid`,
		storeID, owner, auth.SellerID, auth.accessCipher, string(auth.marketsJSON), expires, lease).Scan(&enabled, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCBTProbeStale
	}
	if err != nil {
		return err
	}
	if !enabled {
		return ErrStoreOperationsPaused
	}
	if !current {
		return ErrCBTProbeStale
	}
	return nil
}

func (s *Service) readMarketplaceSyncMapping(ctx context.Context, owner, storeID string, auth AuthorizedStore, expires *time.Time, lease string) (cbtMarketplaceMapping, error) {
	return s.readCBTMarketplaceMappingWithPermit(ctx, auth, func(ctx context.Context) error {
		return s.verifyMarketplaceSyncReadScope(ctx, owner, storeID, auth, expires, lease)
	})
}

// SyncMarketplaceAdditions is a confirmed user action. It changes only the
// locally authorized mapping, not credentials or policy, and performs no
// platform write or token refresh. A read-only store permits this metadata
// read; a paused store does not. The caller must reread after an unknown result.
func (s *Service) SyncMarketplaceAdditions(ctx context.Context, owner, storeID string) (int, error) {
	ctx, cancel := context.WithTimeout(withStoreOperationScope(ctx, owner, storeID, false), 12*time.Second)
	defer cancel()
	row, err := s.snapshot(ctx, owner, storeID)
	if err != nil {
		return 0, err
	}
	if row.operationsPaused {
		return 0, ErrStoreOperationsPaused
	}
	if err := tokenStatusError(row.status); err != nil {
		return 0, err
	}
	if row.lock != nil || row.expires == nil || !row.expires.After(time.Now().Add(12*time.Second)) {
		return 0, ErrCBTProbeStale
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return 0, err
	}
	if !auth.Verified || storeModeScope(owner, storeID, auth.SellerID, auth.Markets) == "" {
		return 0, ErrSiteNotAuthorized
	}
	if err := s.claimC0Probe(auth.SellerID); err != nil {
		return 0, err
	}
	lease, err := s.claimCBTReadLease(ctx, owner, storeID, auth, 30)
	if err != nil {
		return 0, err
	}
	// Sample the exact snapshot and live lease at the last local boundary,
	// not merely before request construction.
	mapping, err := s.readMarketplaceSyncMapping(ctx, owner, storeID, auth, row.expires, lease)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, ErrCBTProbeStale) && !errors.Is(err, ErrStoreOperationsPaused) {
			s.releaseCBTReadLease(ctx, owner, storeID, lease)
		}
		if cbtReadCategory(err) == "identity_mismatch" {
			return 0, ErrCBTMarketplaceMismatch
		}
		return 0, err
	}
	if err := s.verifyMarketplaceSyncReadScope(ctx, owner, storeID, auth, row.expires, lease); err != nil {
		return 0, err
	}
	if len(mapping.additions) == 0 {
		s.releaseCBTReadLease(ctx, owner, storeID, lease)
		return 0, nil
	}
	// Preserve old ordering and identities; no business capability fields are
	// saved from this response. Publication must re-run exact C0 evidence.
	markets := append(append([]Marketplace(nil), auth.Markets...), mapping.additions...)
	packed, err := json.Marshal(markets)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		_ = tx.Rollback(cleanup)
	}()
	var id string
	err = tx.QueryRow(ctx, `UPDATE app.meli_store_connections c
 SET marketplaces=$6::jsonb,marketplaces_checked_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
 AND operations_enabled AND marketplaces_status='verified' AND access_token_ciphertext=$4 AND marketplaces=$5::jsonb
 AND refresh_lock IS NULL AND access_token_expires_at=$7 AND access_token_expires_at>clock_timestamp()
 AND EXISTS (SELECT 1 FROM app.meli_cbt_read_leases l WHERE l.store_id=c.id AND l.owner_user_id=c.owner_user_id
 AND l.lease_id=$8::uuid AND l.lease_until>clock_timestamp())
 RETURNING id::text`, storeID, owner, auth.SellerID, auth.accessCipher, string(auth.marketsJSON), string(packed), row.expires, lease).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrCBTProbeStale
	}
	if err != nil {
		return 0, err
	}
	// C0 evidence contains no identity fingerprint. Explicitly invalidate it
	// atomically. Independent old mode evidence is already scope-key fenced.
	if _, err = tx.Exec(ctx, `DELETE FROM app.meli_cbt_c0_evidence WHERE store_id=$1::uuid AND owner_user_id=$2::uuid`, storeID, owner); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, ErrCBTMarketplaceUnknown
	}
	s.releaseCBTReadLease(ctx, owner, storeID, lease)
	return len(mapping.additions), nil
}
