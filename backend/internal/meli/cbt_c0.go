package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"time"
)

// PublicationEvidence contains only sanitized C0 account metadata.
// It never carries a bearer token, seller/child IDs, or original API payload.
type PublicationEvidence struct {
	Mode                string                    `json:"publication_mode"`
	EvidenceLevel       string                    `json:"mode_evidence_level"`
	SellAllowed         string                    `json:"sell_allowed"`
	UserProductSeller   string                    `json:"user_product_seller"`
	WarehouseManagement string                    `json:"warehouse_management"`
	Sites               []PublicationSiteEvidence `json:"sites"`
	CheckedAt           time.Time                 `json:"checked_at"`
}

type PublicationSiteEvidence struct {
	SiteID                string `json:"site_id"`
	LogisticType          string `json:"logistic_type"`
	BusinessModel         string `json:"business_model"`
	OfficialBusinessModel string `json:"official_business_model,omitempty"`
	PricingModel          string `json:"pricing_model"`
	UserProduct           string `json:"user_product"`
}

const publicationUnverified = "undetermined"

var ErrCBTProbeCooldown = errors.New("CBT C0 probe cooldown is active")
var ErrCBTProbeStale = errors.New("CBT C0 authorization, mapping or newer evidence superseded the probe")

// Each authorized seller permits at most one manual C0 probe per 10 seconds
// within this Go process. The globally unique seller ID comes from the
// owner-verified store, not the caller's UUID spelling.
func (s *Service) claimC0Probe(sellerID string) error {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.probeNext == nil {
		s.probeNext = make(map[string]time.Time)
	}
	now := time.Now()
	if deadline, ok := s.probeNext[sellerID]; ok && now.Before(deadline) {
		return ErrCBTProbeCooldown
	}
	if len(s.probeNext) > 512 {
		for key, deadline := range s.probeNext {
			if !now.Before(deadline) {
				delete(s.probeNext, key)
			}
		}
	}
	s.probeNext[sellerID] = now.Add(10 * time.Second)
	return nil
}

// ProbePublicationMode uses the existing owner-scoped OAuth refresh. Its
// marketplace requests are exclusively GET. The only write is local,
// owner-scoped storage of the sanitized model evidence.
func (s *Service) ProbePublicationMode(ctx context.Context, owner, storeID string) (PublicationEvidence, error) {
	auth, err := s.RequireStoreConnection(ctx, owner, storeID)
	if err != nil {
		return PublicationEvidence{}, err
	}
	if !auth.Verified || len(auth.Markets) == 0 {
		return PublicationEvidence{}, ErrSiteNotAuthorized
	}
	if err := s.claimC0Probe(auth.SellerID); err != nil {
		return PublicationEvidence{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	// Preserve the original manual deadline; the common lease outlives it.
	lease, err := s.claimCBTReadLease(ctx, owner, storeID, auth, 60)
	if err != nil {
		return PublicationEvidence{}, err
	}
	defer s.releaseCBTReadLease(ctx, owner, storeID, lease)
	return s.probeAuthorizedPublicationMode(ctx, owner, storeID, auth)
}

// Called once after each successful OAuth grant, using exactly that grant's
// credentials and mapping. No background job or read-triggered retry.
func (s *Service) probeAfterAuthorization(ctx context.Context, owner, storeID string, auth AuthorizedStore) (PublicationEvidence, error) {
	if !auth.Verified || len(auth.Markets) == 0 {
		return PublicationEvidence{}, ErrSiteNotAuthorized
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	lease, err := s.claimCBTReadLease(ctx, owner, storeID, auth, 30)
	if err != nil {
		// Authorization remains successful. The independent publication
		// diagnostic can recover when the existing C0 attempt finishes.
		return PublicationEvidence{}, err
	}
	defer s.releaseCBTReadLease(ctx, owner, storeID, lease)
	modeLease, modeErr := claimStoreMode(ctx, s.db, owner, storeID, auth, nil)
	if modeErr != nil {
		log.Print("independent store mode lease unavailable after grant")
	}
	proof, probeErr := s.probeAuthorizedPublicationMode(ctx, owner, storeID, auth)
	if err := s.finishStoreMode(ctx, owner, storeID, auth, modeLease, proof, probeErr); err != nil {
		log.Print("independent store mode completion unavailable after grant")
	}
	return proof, probeErr
}

func (s *Service) probeAuthorizedPublicationMode(ctx context.Context, owner, storeID string, auth AuthorizedStore) (PublicationEvidence, error) {
	ctx = withStoreOperationScope(ctx, owner, storeID, false)
	// Lock only at persistence, never during platform calls.
	startedAt := time.Now().UTC()
	evidence, err := s.collectPublicationEvidence(ctx, auth)
	if err != nil {
		return PublicationEvidence{}, err
	}
	packed, err := json.Marshal(evidence)
	if err != nil {
		return PublicationEvidence{}, err
	}
	command, err := s.db.Exec(ctx, `WITH authorized AS (
 SELECT id,owner_user_id FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
 AND access_token_ciphertext=$7 AND marketplaces_status='verified' AND marketplaces=$8::jsonb
 FOR UPDATE
 )
 INSERT INTO app.meli_cbt_c0_evidence
   (store_id,owner_user_id,publication_mode,evidence,checked_at)
 SELECT id,owner_user_id,$4,$5::jsonb,$6 FROM authorized
 ON CONFLICT (store_id) DO UPDATE SET
 publication_mode=EXCLUDED.publication_mode,evidence=EXCLUDED.evidence,checked_at=EXCLUDED.checked_at
 WHERE app.meli_cbt_c0_evidence.owner_user_id=EXCLUDED.owner_user_id
 AND app.meli_cbt_c0_evidence.checked_at<=$9`,
		storeID, owner, auth.SellerID, evidence.Mode, string(packed), evidence.CheckedAt,
		auth.accessCipher, string(auth.marketsJSON), startedAt)
	if err != nil {
		return PublicationEvidence{}, errors.New("could not save CBT account evidence")
	}
	if command.RowsAffected() != 1 {
		return PublicationEvidence{}, ErrCBTProbeStale
	}
	return evidence, nil
}

func (s *Service) collectPublicationEvidence(ctx context.Context, auth AuthorizedStore) (PublicationEvidence, error) {
	self, err := s.readCBTAccountSelf(ctx, auth)
	if err != nil {
		return PublicationEvidence{}, err
	}
	if self.Status.Sell.Allow == nil {
		log.Print("CBT C0 users/me: status.sell.allow missing; publication remains unverified")
	}

	var user struct {
		ID     json.Number `json:"id"`
		SiteID string      `json:"site_id"`
		Tags   []string    `json:"tags"`
	}
	sellerPath := url.PathEscape(auth.SellerID)
	if err := s.readC0JSON(ctx, "/users/"+sellerPath, auth.AccessToken, &user); err != nil {
		return PublicationEvidence{}, fmt.Errorf("CBT seller tags: %w", err)
	}
	if (user.ID != "" && user.ID.String() != auth.SellerID) || (user.SiteID != "" && user.SiteID != "CBT") {
		return PublicationEvidence{}, errors.New("CBT seller tags: identity mismatch")
	}

	sites, err := s.readCBTMarketplaceSites(ctx, auth)
	if err != nil {
		return PublicationEvidence{}, err
	}
	evidence := PublicationEvidence{
		EvidenceLevel:       "c0_read_only_not_publish_approved",
		SellAllowed:         publicationCapability(self.Status.Sell.Allow),
		UserProductSeller:   publicationTag(user.Tags, "user_product_seller"),
		WarehouseManagement: publicationTag(user.Tags, "warehouse_management"),
		CheckedAt:           time.Now().UTC(),
		Sites:               sites,
	}
	evidence.Mode = ClassifyPublicationEvidence(evidence)
	return evidence, nil
}

type cbtAccountSelf struct {
	ID     json.Number `json:"id"`
	SiteID string      `json:"site_id"`
	Status struct {
		Sell struct {
			Allow *bool `json:"allow"`
		} `json:"sell"`
	} `json:"status"`
}

func (s *Service) readCBTAccountSelf(ctx context.Context, auth AuthorizedStore) (cbtAccountSelf, error) {
	var self cbtAccountSelf
	if err := s.readC0JSON(ctx, "/users/me", auth.AccessToken, &self); err != nil {
		return cbtAccountSelf{}, fmt.Errorf("CBT users/me: %w", err)
	}
	if self.ID.String() != auth.SellerID {
		return cbtAccountSelf{}, cbtReadFailure{"CBT users/me: seller id mismatch", "identity_mismatch", 0}
	}
	if self.SiteID != "CBT" {
		return cbtAccountSelf{}, cbtReadFailure{"CBT users/me: site_id is not CBT", "identity_mismatch", 0}
	}
	return self, nil
}

// Both probes use exactly the same parent/child identity and site mapping checks.
func (s *Service) readCBTMarketplaceSites(ctx context.Context, auth AuthorizedStore) ([]PublicationSiteEvidence, error) {
	sellerPath := url.PathEscape(auth.SellerID)
	var mapping struct {
		UserID       json.Number `json:"user_id"`
		SiteID       string      `json:"site_id"`
		Marketplaces []struct {
			UserID        json.Number `json:"user_id"`
			SiteID        string      `json:"site_id"`
			LogisticType  string      `json:"logistic_type"`
			BusinessModel string      `json:"business_model"`
			PricingModel  string      `json:"pricing_model"`
			UserProduct   *bool       `json:"user_product"`
		} `json:"marketplaces"`
	}
	if err := s.readC0JSON(ctx, "/marketplace/users/"+sellerPath, auth.AccessToken, &mapping); err != nil {
		return nil, fmt.Errorf("CBT marketplace mapping: %w", err)
	}
	if mapping.UserID.String() != auth.SellerID || mapping.SiteID != "CBT" || mapping.Marketplaces == nil || len(mapping.Marketplaces) != len(auth.Markets) || len(mapping.Marketplaces) > 32 {
		return nil, cbtReadFailure{"CBT marketplace identity or mapping changed: verify store authorization", "identity_mismatch", 0}
	}
	expected := make(map[string]string, len(auth.Markets))
	for _, m := range auth.Markets {
		expected[m.SiteID+"|"+m.LogisticType] = m.UserID.String()
	}
	seen := make(map[string]bool, len(mapping.Marketplaces))
	sites := make([]PublicationSiteEvidence, 0, len(mapping.Marketplaces))
	for _, m := range mapping.Marketplaces {
		key := m.SiteID + "|" + m.LogisticType
		child, ok := expected[key]
		if !ok || seen[key] || child != m.UserID.String() {
			return nil, cbtReadFailure{"CBT marketplace mapping differs from authorized store", "identity_mismatch", 0}
		}
		seen[key] = true
		sites = append(sites, PublicationSiteEvidence{
			SiteID: m.SiteID, LogisticType: m.LogisticType,
			BusinessModel:         publicationBusinessModel(m.BusinessModel),
			OfficialBusinessModel: officialBusinessModel(m.BusinessModel),
			PricingModel:          publicationPricingModel(m.PricingModel),
			UserProduct:           publicationCapability(m.UserProduct),
		})
	}
	return sites, nil
}

// Keep the existing C0 error messages while providing bounded, non-secret
// diagnostic fields to the independent display probe. No response or URL retained.
type cbtReadFailure struct {
	message, category string
	status            int
}

func (e cbtReadFailure) Error() string { return e.message }

func cbtReadCategory(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, ErrStoreOperationsPaused) {
		return "store_paused"
	}
	if errors.Is(err, ErrCBTProbeStale) || errors.Is(err, ErrStoreNotFound) || errors.Is(err, ErrReauthorizationRequired) || errors.Is(err, ErrRefreshUnknown) || errors.Is(err, ErrSiteNotAuthorized) {
		return "authorization_changed"
	}
	var failure cbtReadFailure
	if errors.As(err, &failure) {
		return failure.category
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return "deadline"
	}
	return "unavailable"
}

func (s *Service) readC0JSON(ctx context.Context, path, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.apiURL+path, nil)
	if err != nil {
		return cbtReadFailure{"invalid CBT read request", "invalid_request", 0}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if err := s.checkStoreReadPermit(ctx); err != nil {
		return err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return cbtReadFailure{"CBT account read unavailable", cbtReadCategory(err), 0}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return cbtReadFailure{fmt.Sprintf("CBT account read rejected (HTTP %d)", res.StatusCode), "http_rejected", res.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 128*1024+1))
	if err != nil || len(body) > 128*1024 {
		category := "invalid_response_size"
		if err != nil {
			category = cbtReadCategory(err)
		}
		return cbtReadFailure{"invalid CBT response size", category, 0}
	}
	if err = json.Unmarshal(body, out); err != nil {
		return cbtReadFailure{"invalid CBT response shape", "invalid_response_shape", 0}
	}
	return nil
}

func publicationCapability(v *bool) string {
	if v == nil {
		return "unverified"
	}
	if *v {
		return "enabled"
	}
	return "disabled"
}
func publicationTag(tags []string, name string) string {
	if tags == nil {
		return "unverified"
	}
	for _, tag := range tags {
		if tag == name {
			return "present"
		}
	}
	return "absent"
}
func publicationBusinessModel(v string) string {
	if v == "" {
		return "unverified"
	}
	if v == "CBT CN Fulfillment Managed" {
		return v
	}
	return "other"
}

// officialBusinessModel preserves only documented values, independently of routing.
func officialBusinessModel(v string) string {
	switch v {
	case "CBT CN International Drop Shipping", "CBT US International Drop Shipping",
		"CBT CN Fulfillment", "CBT CN Fulfillment Managed", "CBT US Fulfillment",
		"CBT Local Fulfillment", "CBT Local Cross Dock":
		return v
	case "":
		return "unverified"
	default:
		return "unknown"
	}
}

func publicationPricingModel(v string) string {
	switch v {
	case "price", "listing_price", "net_proceeds":
		return v
	case "":
		return "unverified"
	default:
		return "other"
	}
}

// These are routing candidates, not permission to POST.
// A store is classified as Fully Managed only when EVERY mapped child
// explicitly agrees. Unknown non-managed business_model values alone do not
// establish a route; explicit UP flags plus remote logistics on every child
// and an absent warehouse tag can identify standard CBT UP independently.
// Legacy eligibility always needs separate write-permission verification.
func ClassifyPublicationEvidence(e PublicationEvidence) string {
	if e.SellAllowed != "enabled" || len(e.Sites) == 0 {
		return publicationUnverified
	}
	managedCount := 0
	hasUnknown := false
	hasEnabledUP := false
	allRemoteUP := true
	for _, site := range e.Sites {
		if site.LogisticType != "remote" || site.UserProduct != "enabled" {
			allRemoteUP = false
		}
		if site.BusinessModel == "CBT CN Fulfillment Managed" {
			managedCount++
		}
		if site.BusinessModel == "other" {
			hasUnknown = true
		}
		if site.UserProduct == "enabled" {
			hasEnabledUP = true
		}
	}
	if managedCount > 0 {
		if managedCount == len(e.Sites) {
			return "fully_managed"
		}
		return publicationUnverified
	}
	// Apply the same independent-evidence gate to missing and unknown
	// business_model values. A missing field is not stronger evidence.
	if e.UserProductSeller == "present" && e.WarehouseManagement == "absent" && allRemoteUP {
		return "standard_up"
	}
	if !hasUnknown && e.UserProductSeller == "absent" && !hasEnabledUP {
		return "legacy_candidate"
	}
	return publicationUnverified
}
