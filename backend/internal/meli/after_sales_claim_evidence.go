package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/jackc/pgx/v5"
)

type AfterSalesClaimEvidence struct {
	ClaimCheckedAt time.Time  `json:"claim_checked_at"`
	CheckedAt      time.Time  `json:"checked_at"`
	ReasonID       string     `json:"reason_id,omitempty"`
	ReasonDetail   string     `json:"reason_detail,omitempty"`
	Reputation     string     `json:"affects_reputation,omitempty"`
	HasIncentive   *bool      `json:"has_incentive,omitempty"`
	DueDate        *time.Time `json:"reputation_due_date,omitempty"`
}

var claimReasonEvidenceID = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)

// This bounded, user-initiated query uses authenticated official read endpoints
// only. Reason detail is preserved in the platform's language. It is not a
// responsibility finding and cannot be used to authorize a claim action.
func (s *Service) ReadAfterSalesClaimEvidence(ctx context.Context, owner string, t AfterSalesTarget) (AfterSalesClaimEvidence, error) {
	var result AfterSalesClaimEvidence
	if !s.cfg.AfterSalesClaimMessagesEnabled {
		return result, ErrAfterSalesSyncDisabled
	}
	if !t.valid(owner, "marketplace_claims") {
		return result, ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(withStoreActionScope(ctx, owner, t.Store, storeSafeRead, false), 15*time.Second)
	defer cancel()
	if err := s.requireStoreAction(ctx, owner, t.Store, storeSafeRead, false); err != nil {
		return result, err
	}
	var parent, reason, resourceType, related string
	err := s.db.QueryRow(ctx, `SELECT parent_seller_id,reason_code,resource_type,COALESCE(related_id,''),checked_at FROM app.meli_claim_notifications
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5`,
		owner, t.Store, t.Site, t.Seller, t.Resource).Scan(&parent, &reason, &resourceType, &related, &result.ClaimCheckedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrSiteNotAuthorized
	}
	if err != nil {
		return result, err
	}
	auth, err := s.RequireStoreConnection(ctx, owner, t.Store)
	if err != nil {
		return result, err
	}
	child, err := customerSeller(auth, t.Seller, t.Seller, t.Site)
	if err != nil || child != t.Seller || auth.SellerID != parent || !auth.Verified {
		return result, notifications.ErrScope
	}
	snapshot, err := s.snapshot(ctx, owner, t.Store)
	if err != nil {
		return result, err
	}
	// Recheck immediately before each HTTP dispatch, after shared pacing.
	verify := func(ctx context.Context) error {
		current, err := s.snapshot(ctx, owner, t.Store)
		if err != nil {
			return err
		}
		if current.operationsPaused {
			return ErrStoreOperationsPaused
		}
		if current.status != "connected" || current.sellerID != auth.SellerID || current.marketsStatus != "verified" ||
			current.lock != nil || snapshot.expires == nil || current.expires == nil || !current.expires.After(time.Now()) ||
			!current.expires.Equal(*snapshot.expires) || !bytes.Equal(current.accessCipher, auth.accessCipher) ||
			!bytes.Equal(current.marketsJSON, auth.marketsJSON) {
			return notifications.ErrScope
		}
		return nil
	}
	ctx = context.WithValue(ctx, listingReadPermitKey{}, listingReadPermit(verify))
	// No broad claim scan. Reauthorize this claim through the exact resource
	// endpoint before using its reputation and reason endpoints.
	job := notifications.Job{OwnerID: owner, StoreID: t.Store, ParentSellerID: parent, NotificationUserID: t.Seller, Topic: "marketplace_claims", ResourceID: t.Resource}
	path := "/marketplace/v2/claims/" + t.Resource
	var raw json.RawMessage
	status, err := s.orderGET(ctx, auth.AccessToken, path, &raw)
	if err != nil {
		return result, err
	}
	n, err := decodeMarketplaceStatusNotice(raw, job, auth, time.Now())
	if status != http.StatusOK || err != nil || n.seller != t.Seller || n.site != t.Site || n.claim.sellerRoleCount != 1 || n.reason != reason || n.resourceType != resourceType || n.related != related {
		return result, notifications.ErrScope
	}
	result.ReasonID = reason
	var reputation struct {
		Affects   string     `json:"affects_reputation"`
		Incentive *bool      `json:"has_incentive"`
		Due       *time.Time `json:"due_date"`
	}
	status, err = s.orderGET(ctx, auth.AccessToken, path+"/affects-reputation", &reputation)
	if err != nil {
		return result, err
	}
	if status == http.StatusOK {
		switch reputation.Affects {
		case "affected", "not_affected", "not_applies":
			result.Reputation, result.HasIncentive, result.DueDate = reputation.Affects, reputation.Incentive, reputation.Due
		}
	}
	if claimReasonEvidenceID.MatchString(reason) {
		var detail struct {
			ID     string `json:"id"`
			Detail string `json:"detail"`
			Filter struct {
				Sites *[]string `json:"site_id"`
			} `json:"filter"`
		}
		status, detailErr := s.orderGET(ctx, auth.AccessToken, "/marketplace/v2/claims/reasons/"+reason, &detail)
		// A missing reason response cannot erase separate reputation evidence.
		// It remains unknown; no language or reason is inferred from its prefix.
		if detailErr == nil && status == http.StatusOK && detail.ID == reason && len(detail.Detail) <= 4096 && strings.TrimSpace(detail.Detail) != "" {
			siteOK := false
			if detail.Filter.Sites != nil {
				for _, site := range *detail.Filter.Sites {
					if site == t.Site {
						siteOK = true
					}
				}
			}
			if siteOK {
				result.ReasonDetail = detail.Detail
			}
		}
	}
	// Reject evidence if owner, mapping, stored claim or token changed while
	// the reads were in flight. No token or raw provider JSON leaves Go.
	if err := verify(ctx); err != nil {
		return AfterSalesClaimEvidence{}, err
	}
	var current bool
	err = s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_claim_notifications n
 JOIN app.meli_store_connections c ON c.id=n.store_id AND c.owner_user_id=n.owner_user_id AND c.seller_id=n.parent_seller_id
 WHERE n.owner_user_id=$1 AND n.store_id=$2 AND n.site_id=$3 AND n.seller_id=$4 AND n.claim_id=$5
 AND n.checked_at=$6 AND n.reason_code=$7 AND c.status='connected' AND c.marketplaces_status='verified'
 AND c.operations_enabled AND c.access_token_ciphertext=$8 AND c.marketplaces=$9::jsonb
 AND n.resource_type=$10 AND COALESCE(n.related_id,'')=$11 AND c.access_token_expires_at=$12 AND c.access_token_expires_at>now() AND c.refresh_lock IS NULL)`,
		owner, t.Store, t.Site, t.Seller, t.Resource, result.ClaimCheckedAt, reason, auth.accessCipher, string(auth.marketsJSON), resourceType, related, snapshot.expires).Scan(&current)
	if err != nil {
		return AfterSalesClaimEvidence{}, err
	}
	if !current {
		return AfterSalesClaimEvidence{}, notifications.ErrScope
	}
	result.CheckedAt = time.Now().UTC()
	return result, nil
}
