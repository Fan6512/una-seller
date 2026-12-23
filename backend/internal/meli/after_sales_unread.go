package meli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
)

type AfterSalesUnreadHint struct {
	StoreID     string    `json:"store_id"`
	SiteID      string    `json:"site_id"`
	SellerID    string    `json:"seller_id"`
	PackID      string    `json:"pack_id"`
	UnreadCount int       `json:"unread_count"`
	ObservedAt  time.Time `json:"observed_at"`
}

type unreadInventory struct {
	UserID  json.RawMessage `json:"userId"`
	Results *[]struct {
		Resource string `json:"resource"`
		Count    *int   `json:"count"`
	} `json:"results"`
}

// The only non-authoritative identity exception is an explicit numeric zero
// observed on authenticated CBT inventory. Never accept a missing or different
// nonzero ID, and never use inventory identity to authorize a pack or a job.
func unreadInventoryHints(in unreadInventory, notifiedUser string) ([]string, []int32, error) {
	if in.Results == nil || len(*in.Results) > 1000 {
		return nil, nil, ErrOrderInvalidResponse
	}
	var user notificationID
	if json.Unmarshal(in.UserID, &user) != nil || (user.String() != notifiedUser && string(in.UserID) != "0") {
		return nil, nil, ErrOrderInvalidResponse
	}
	packs := make([]string, 0, len(*in.Results))
	counts := make([]int32, 0, len(*in.Results))
	seen := make(map[string]bool)
	for _, item := range *in.Results {
		pack, ok := strings.CutPrefix(item.Resource, "/packs/")
		if !ok || pack == "0" || !orderNumber(pack) || seen[pack] || item.Count == nil ||
			*item.Count < 1 || *item.Count > 1000000 {
			return nil, nil, ErrOrderInvalidResponse
		}
		seen[pack] = true
		packs = append(packs, pack)
		counts = append(counts, int32(*item.Count))
	}
	return packs, counts, nil
}

// The only background platform request in explicit-open mode is the unread
// inventory. Never issue a message/pack GET here (even when the index fails).
func (s *Service) prepareUnreadHints(ctx context.Context, job notifications.Job, auth AuthorizedStore) (notifications.VerifiedResource, error) {
	ctx = withStoreOperationScope(ctx, job.OwnerID, job.StoreID, true)
	if !notificationStoreMatches(auth, job) {
		return notifications.VerifiedResource{}, notifications.ErrScope
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	q := url.Values{"role": {"seller"}, "tag": {"post_sale"}, "user_id": {job.NotificationUserID}}
	var inventory unreadInventory
	observed := time.Now().UTC().Truncate(time.Microsecond)
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/messages/unread?"+q.Encode(), &inventory)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return notifications.VerifiedResource{}, &notifications.Deferred{Cause: ErrOrderShipmentDenied, Reason: notifications.DeferAuthorization, Delay: time.Minute}
	}
	if err != nil {
		return notifications.VerifiedResource{}, notificationAuthError(messagePlatformFailure(err))
	}
	if status != http.StatusOK {
		return notifications.VerifiedResource{}, notifications.ErrMessagePlatformRead
	}
	packs, counts, err := unreadInventoryHints(inventory, job.NotificationUserID)
	if err != nil {
		return notifications.VerifiedResource{}, messagePlatformFailure(err)
	}
	if len(packs) == 0 {
		return notifications.VerifiedResource{}, notifications.ErrMessageOrderUnresolved
	}
	return notifications.VerifiedResource{Topic: job.Topic, SellerID: job.NotificationUserID, HintOnly: true,
		Apply: func(ctx context.Context, tx notifications.LocalWriter) error {
			// The worker has re-locked the notified store mapping. Intersect
			// positive index hints with exact local order scopes and recheck
			// current authorization in this same statement. Ambiguous or
			// omitted packs are not read, deleted or set to zero.
			var matched, written int
			err := tx.QueryRow(ctx, `WITH candidates AS (
	SELECT DISTINCT c.id AS store_id,c.owner_user_id,c.seller_id AS parent_seller_id,
		o.site_id,o.seller_id,o.pack_id,h.unread_count
	FROM app.meli_store_connections c
	JOIN app.meli_orders o ON o.store_id=c.id
	JOIN unnest($5::text[],$6::integer[]) AS h(pack_id,unread_count) ON h.pack_id=o.pack_id
	WHERE c.id=$2::uuid AND c.owner_user_id=$1::uuid AND c.seller_id=$3
	AND c.status='connected' AND c.marketplaces_status='verified'
	AND ($4=$3 OR o.seller_id=$4)
	AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m
		WHERE m->>'site_id'=o.site_id AND m->>'user_id'=o.seller_id)
	AND NOT EXISTS (SELECT 1 FROM app.meli_orders other WHERE other.store_id=c.id AND other.pack_id=o.pack_id
		AND (other.site_id<>o.site_id OR other.seller_id<>o.seller_id))
	), written AS (
	INSERT INTO app.meli_after_sales_unread_hints(store_id,owner_user_id,parent_seller_id,site_id,seller_id,pack_id,unread_count,observed_at)
	SELECT store_id,owner_user_id,parent_seller_id,site_id,seller_id,pack_id,unread_count,$7 FROM candidates
	ON CONFLICT(store_id,site_id,seller_id,pack_id) DO UPDATE
	SET unread_count=EXCLUDED.unread_count,observed_at=EXCLUDED.observed_at
	WHERE meli_after_sales_unread_hints.owner_user_id=EXCLUDED.owner_user_id
	AND meli_after_sales_unread_hints.parent_seller_id=EXCLUDED.parent_seller_id
	AND meli_after_sales_unread_hints.observed_at<=EXCLUDED.observed_at
	RETURNING 1)
	SELECT (SELECT count(*) FROM candidates),(SELECT count(*) FROM written)`,
				job.OwnerID, job.StoreID, job.ParentSellerID, job.NotificationUserID, packs, counts, observed).Scan(&matched, &written)
			if err == nil && matched == 0 {
				return notifications.ErrMessageOrderUnresolved
			}
			return err
		}}, nil
}

func (s *Service) listAfterSalesUnreadHints(ctx context.Context, owner, store, site string) ([]AfterSalesUnreadHint, error) {
	rows, err := s.db.Query(ctx, `SELECT h.store_id::text,h.site_id,h.seller_id,h.pack_id,h.unread_count,h.observed_at
	FROM app.meli_after_sales_unread_hints h
	JOIN app.meli_store_connections c ON c.id=h.store_id AND c.owner_user_id=h.owner_user_id AND c.seller_id=h.parent_seller_id
	WHERE h.owner_user_id=$1::uuid AND ($2='' OR h.store_id::text=$2) AND ($3='' OR h.site_id=$3)
	AND (h.handled_at IS NULL OR h.handled_at<h.observed_at)
	AND c.status='connected' AND c.marketplaces_status='verified'
	AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'site_id'=h.site_id AND m->>'user_id'=h.seller_id)
	AND EXISTS (SELECT 1 FROM app.meli_orders o WHERE o.store_id=c.id AND o.site_id=h.site_id AND o.seller_id=h.seller_id AND o.pack_id=h.pack_id)
	AND NOT EXISTS (SELECT 1 FROM app.meli_orders o WHERE o.store_id=c.id AND o.pack_id=h.pack_id
		AND (o.site_id<>h.site_id OR o.seller_id<>h.seller_id))
	ORDER BY h.observed_at DESC,h.pack_id,h.store_id LIMIT 50`, owner, store, site)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hints []AfterSalesUnreadHint
	for rows.Next() {
		var hint AfterSalesUnreadHint
		if err := rows.Scan(&hint.StoreID, &hint.SiteID, &hint.SellerID, &hint.PackID, &hint.UnreadCount, &hint.ObservedAt); err != nil {
			return nil, err
		}
		hints = append(hints, hint)
	}
	return hints, rows.Err()
}
