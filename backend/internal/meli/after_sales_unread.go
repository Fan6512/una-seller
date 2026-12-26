package meli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/jackc/pgx/v5"
)

type AfterSalesUnreadHint struct {
	AfterSalesProduct
	parentSellerID string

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
	return s.prepareUnreadHintsForRead(ctx, job, auth, false)
}

func (s *Service) prepareUnreadHintsForRead(ctx context.Context, job notifications.Job, auth AuthorizedStore, manual bool) (notifications.VerifiedResource, error) {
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
		if manual {
			return notifications.VerifiedResource{}, ListingPlatformError(status)
		}
		return notifications.VerifiedResource{}, &notifications.Deferred{Cause: ErrOrderShipmentDenied, Reason: notifications.DeferAuthorization, Delay: time.Minute}
	}
	if err != nil {
		if manual {
			return notifications.VerifiedResource{}, err
		}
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
		return notifications.VerifiedResource{}, notifications.ErrMessageUnreadEmpty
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
	AND c.operations_enabled AND c.messages_enabled
	AND ($4=$3 OR o.seller_id=$4)
	AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m
		WHERE m->>'site_id'=o.site_id AND m->>'user_id'=o.seller_id)
	AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'user_id'=o.seller_id AND m->>'site_id' IS DISTINCT FROM o.site_id)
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
				return notifications.ErrMessageUnreadUnmatched
			}
			return err
		}}, nil
}

func (s *Service) listAfterSalesUnreadHints(ctx context.Context, owner, store, site string) ([]AfterSalesUnreadHint, error) {
	rows, err := s.db.Query(ctx, `SELECT h.store_id::text,h.site_id,h.seller_id,h.parent_seller_id,h.pack_id,h.unread_count,h.observed_at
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
		if err := rows.Scan(&hint.StoreID, &hint.SiteID, &hint.SellerID, &hint.parentSellerID, &hint.PackID, &hint.UnreadCount, &hint.ObservedAt); err != nil {
			return nil, err
		}
		hints = append(hints, hint)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	targets := make([]afterSalesProductTarget, 0, len(hints))
	for i, hint := range hints {
		targets = append(targets, afterSalesProductTarget{i, hint.StoreID, hint.SiteID, hint.parentSellerID, hint.SellerID, "pack", hint.PackID})
	}
	products, err := s.afterSalesProducts(ctx, owner, targets)
	if err != nil {
		return nil, err
	}
	for i := range hints {
		hints[i].AfterSalesProduct = products[i]
	}
	return hints, nil
}

// Discover only positive unread-index hints on one explicitly chosen store;
// no pack content read, no read-state changes, and no erase-on-empty.
func (s *Service) DiscoverAfterSalesUnread(ctx context.Context, owner, store string) (string, error) {
	if !s.cfg.AfterSalesExplicitOpenEnabled {
		return "", ErrAfterSalesSyncDisabled
	}
	if !validUUID(owner) || !validUUID(store) {
		return "", ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(withStoreOperationScope(ctx, owner, store, true), 15*time.Second)
	defer cancel()
	if err := s.requireStoreMessages(ctx, owner, store); err != nil {
		return "", err
	}
	auth, err := s.RequireStoreConnection(ctx, owner, store)
	if err != nil {
		return "", err
	}
	if !auth.Verified {
		return "", notifications.ErrScope
	}
	job := notifications.Job{OwnerID: owner, StoreID: store, ParentSellerID: auth.SellerID, NotificationUserID: auth.SellerID, Topic: messageTopic}
	hints, err := s.prepareUnreadHintsForRead(ctx, job, auth, true)
	if err == notifications.ErrMessageUnreadEmpty {
		return "empty", nil
	}
	if err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var permitted bool
		err := tx.QueryRow(ctx, `SELECT operations_enabled AND messages_enabled FROM app.meli_store_connections
		 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
		 AND marketplaces_status='verified' AND access_token_ciphertext=$4 AND marketplaces=$5::jsonb FOR SHARE`,
			store, owner, auth.SellerID, auth.accessCipher, string(auth.marketsJSON)).Scan(&permitted)
		if err == pgx.ErrNoRows {
			return notifications.ErrScope
		}
		if err != nil {
			return err
		}
		if !permitted {
			return ErrStoreMessagesPaused
		}
		return hints.Apply(ctx, tx)
	})
	if err == notifications.ErrMessageUnreadUnmatched {
		return "unmatched", nil
	}
	if err != nil {
		return "", err
	}
	return "observed", nil
}

type AfterSalesOrderConversation struct {
	Store  string `json:"store_id"`
	Site   string `json:"site_id"`
	Seller string `json:"seller_id"`
	Pack   string `json:"pack_id"`
}

// Resolve an explicitly entered, exact local order ID, never a global search
// or a platform read. Duplicate/ambiguous rows fail closed.
func (s *Service) ResolveAfterSalesOrderConversation(ctx context.Context, owner, store, order string) (AfterSalesOrderConversation, error) {
	if !validUUID(owner) || !validUUID(store) || !orderNumber(order) || order == "0" {
		return AfterSalesOrderConversation{}, ErrInvalidAfterSalesFilter
	}
	rows, err := s.db.Query(ctx, `SELECT o.site_id,o.seller_id,o.pack_id FROM app.meli_orders o
	JOIN app.meli_store_connections c ON c.id=o.store_id AND c.owner_user_id=$1::uuid
	WHERE c.id=$2::uuid AND c.status='connected' AND c.marketplaces_status='verified' AND o.order_id=$3
	  AND coalesce(o.pack_id,'')<>'' LIMIT 2`, owner, store, order)
	if err != nil {
		return AfterSalesOrderConversation{}, err
	}
	defer rows.Close()
	out := AfterSalesOrderConversation{Store: store}
	matches := 0
	for rows.Next() {
		if err = rows.Scan(&out.Site, &out.Seller, &out.Pack); err != nil {
			return AfterSalesOrderConversation{}, err
		}
		matches++
	}
	if err = rows.Err(); err != nil {
		return AfterSalesOrderConversation{}, err
	}
	rows.Close()
	if matches != 1 {
		return AfterSalesOrderConversation{}, ErrSiteNotAuthorized
	}
	if _, err = exactAfterSalesOrderPack(ctx, s.db, owner, store, packScope{out.Site, out.Seller, out.Pack}); err != nil {
		return AfterSalesOrderConversation{}, err
	}
	return out, nil
}
