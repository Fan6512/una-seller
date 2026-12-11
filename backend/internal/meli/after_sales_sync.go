package meli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/jackc/pgx/v5"
)

var ErrAfterSalesSyncDisabled = errors.New("after-sales conversation sync disabled")

const messageTopic = "marketplace_messages"
const packMessagePageSize = 30
const packMessagePageCap = 5

type packScope struct{ site, seller, pack string }

func (p packScope) valid() bool {
	return orderSitePattern.MatchString(p.site) && p.site != "CBT" &&
		p.seller != "0" && orderNumber(p.seller) && p.pack != "0" && orderNumber(p.pack)
}

func (s *Service) hasLocalPack(ctx context.Context, owner, store string, p packScope) (bool, error) {
	var found bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (
	SELECT 1 FROM app.meli_store_connections c WHERE c.id=$2::uuid
	AND c.owner_user_id=$1::uuid AND c.status='connected' AND c.marketplaces_status='verified'
	AND (EXISTS (SELECT 1 FROM app.meli_orders o WHERE o.store_id=c.id
		AND o.site_id=$3 AND o.seller_id=$4 AND o.pack_id=$5)
	  OR EXISTS (SELECT 1 FROM app.meli_customer_notifications n WHERE n.store_id=c.id
		AND n.owner_user_id=c.owner_user_id AND n.parent_seller_id=c.seller_id
		AND n.site_id=$3 AND n.seller_id=$4 AND n.related_id=$5 AND n.topic='marketplace_messages')))`,
		owner, store, p.site, p.seller, p.pack).Scan(&found)
	return found, err
}

// RefreshAfterSalesConversation writes only to UNA's customer message cache.
// The local list GET stays side-effect-free, including pagination and prefetch.
func (s *Service) RefreshAfterSalesConversation(ctx context.Context, owner, store, site, seller, pack string) error {
	p := packScope{site, seller, pack}
	if !validUUID(owner) || !validUUID(store) || !p.valid() {
		return ErrInvalidAfterSalesFilter
	}
	if !s.cfg.AfterSalesConversationSyncEnabled {
		return ErrAfterSalesSyncDisabled
	}
	ctx, cancel := context.WithTimeout(ctx, 11*time.Second)
	defer cancel()
	known, err := s.hasLocalPack(ctx, owner, store, p)
	if err != nil {
		return err
	}
	if !known {
		return ErrSiteNotAuthorized
	}
	auth, err := s.RequireStoreConnection(ctx, owner, store)
	if err != nil {
		return err
	}
	job := notifications.Job{OwnerID: owner, StoreID: store, ParentSellerID: auth.SellerID,
		NotificationUserID: seller, Topic: messageTopic}
	notices, err := s.fetchPackMessages(ctx, job, auth, p)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		return applyPackMessages(ctx, tx, job, p, notices)
	})
}

type packMessagePage struct {
	Paging *struct {
		Limit  *int `json:"limit"`
		Offset *int `json:"offset"`
		Total  *int `json:"total"`
	} `json:"paging"`
	Messages *[]json.RawMessage `json:"messages"`
}

func (s *Service) fetchPackMessages(ctx context.Context, job notifications.Job, auth AuthorizedStore, p packScope) ([]customerNotice, error) {
	if child, err := customerSeller(auth, job.NotificationUserID, p.seller, p.site); err != nil || child != p.seller {
		return nil, notifications.ErrScope
	}
	seen := make(map[string]bool)
	total, offset := -1, 0
	started := time.Now().UTC().Truncate(time.Microsecond)
	var notices []customerNotice
	for pageNumber := 0; pageNumber < packMessagePageCap; pageNumber++ {
		query := url.Values{"tag": {"post_sale"}, "mark_as_read": {"false"},
			"limit": {strconv.Itoa(packMessagePageSize)}, "offset": {strconv.Itoa(offset)}}
		var page packMessagePage
		status, err := s.orderGET(ctx, auth.AccessToken,
			"/messages/packs/"+p.pack+"/sellers/"+p.seller+"?"+query.Encode(), &page)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK || page.Paging == nil || page.Paging.Offset == nil || page.Paging.Total == nil ||
			page.Paging.Limit == nil || page.Messages == nil {
			return nil, ErrOrderInvalidResponse
		}
		limit, pageOffset, gotTotal := *page.Paging.Limit, *page.Paging.Offset, *page.Paging.Total
		if limit < 1 || limit > packMessagePageSize || pageOffset != offset || gotTotal < 0 || gotTotal > packMessagePageSize*packMessagePageCap ||
			(total >= 0 && gotTotal != total) || len(*page.Messages) != min(limit, gotTotal-offset) {
			return nil, ErrOrderInvalidResponse
		}
		total = gotTotal
		for _, raw := range *page.Messages {
			var id struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(raw, &id) != nil || !notifications.ValidResourceID(messageTopic, id.ID) || seen[id.ID] {
				return nil, ErrOrderInvalidResponse
			}
			seen[id.ID] = true
			n, err := decodeCustomerMessage(raw, id.ID, job, auth, started)
			if err != nil {
				return nil, err
			}
			if n.site != p.site || n.seller != p.seller || n.related != p.pack {
				return nil, notifications.ErrScope
			}
			notices = append(notices, n)
		}
		offset += len(*page.Messages)
		if offset == total {
			return notices, nil
		}
	}
	return nil, ErrOrderInvalidResponse
}

func applyPackMessages(ctx context.Context, tx notifications.LocalWriter, job notifications.Job, p packScope, notices []customerNotice) error {
	if err := recheckNotificationSiteSeller(ctx, tx, job, p.seller, p.seller, p.site); err != nil {
		return err
	}
	sort.Slice(notices, func(i, j int) bool { return notices[i].id < notices[j].id })
	for _, notice := range notices {
		if err := upsertCustomerNotice(ctx, tx, job, notice); err != nil {
			return err
		}
	}
	return nil
}

// A marketplace_messages notification carries a message ID, not a pack ID.
// Resolve an already-known message locally; otherwise consult the documented
// unread inventory for the notification user, using only locally proven packs.
// Never fall back to the legacy single-message GET: its read-state behavior
// has not been verified. Worker retries keep unmatched events out of "done".
func (s *Service) preparePackNotification(ctx context.Context, job notifications.Job, auth AuthorizedStore) (notifications.VerifiedResource, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	candidates, err := s.notificationPackCandidates(ctx, job, auth)
	if err != nil {
		return notifications.VerifiedResource{}, notificationAuthError(err)
	}
	for _, p := range candidates {
		notices, err := s.fetchPackMessages(ctx, job, auth, p)
		if errors.Is(err, ListingPlatformError(http.StatusNotFound)) || errors.Is(err, ListingPlatformError(http.StatusForbidden)) {
			continue // Another already-authorized candidate may hold the notified ID.
		}
		if err != nil {
			return notifications.VerifiedResource{}, notificationAuthError(err)
		}
		for _, n := range notices {
			if n.id == job.ResourceID {
				return notifications.VerifiedResource{Topic: job.Topic, ResourceID: n.id, SellerID: n.seller,
					Apply: func(ctx context.Context, tx notifications.LocalWriter) error {
						return applyPackMessages(ctx, tx, job, p, notices)
					}}, nil
			}
		}
	}
	return notifications.VerifiedResource{}, ErrOrderInvalidResponse
}

func (s *Service) notificationPackCandidates(ctx context.Context, job notifications.Job, auth AuthorizedStore) ([]packScope, error) {
	rows, err := s.db.Query(ctx, `SELECT DISTINCT site_id,seller_id,related_id
	FROM app.meli_customer_notifications WHERE owner_user_id=$1::uuid AND store_id=$2::uuid
	AND parent_seller_id=$3 AND topic='marketplace_messages' AND resource_id=$4
	AND related_id IS NOT NULL AND ($5=$3 OR seller_id=$5) LIMIT 2`,
		job.OwnerID, job.StoreID, job.ParentSellerID, job.ResourceID, job.NotificationUserID)
	if err != nil {
		return nil, err
	}
	var known []packScope
	for rows.Next() {
		var p packScope
		if err := rows.Scan(&p.site, &p.seller, &p.pack); err != nil {
			rows.Close()
			return nil, err
		}
		if p.valid() {
			known = append(known, p)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(known) > 1 {
		if err == nil {
			err = notifications.ErrScope
		}
		return nil, err
	}
	if len(known) == 1 {
		return known, nil
	}
	q := url.Values{"role": {"seller"}, "tag": {"post_sale"}, "user_id": {job.NotificationUserID}}
	var inventory struct {
		UserID  notificationID `json:"userId"`
		Results *[]struct {
			Resource string `json:"resource"`
		} `json:"results"`
	}
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/messages/unread?"+q.Encode(), &inventory)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || inventory.UserID.String() != job.NotificationUserID ||
		inventory.Results == nil || len(*inventory.Results) > 1000 {
		return nil, ErrOrderInvalidResponse
	}
	packs := make([]string, 0, len(*inventory.Results))
	for _, item := range *inventory.Results {
		pack, ok := strings.CutPrefix(item.Resource, "/packs/")
		if !ok || pack == "0" || !orderNumber(pack) {
			return nil, ErrOrderInvalidResponse
		}
		packs = append(packs, pack)
	}
	rows, err = s.db.Query(ctx, `SELECT o.site_id,o.seller_id,o.pack_id
	FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
	WHERE c.id=$2::uuid AND c.owner_user_id=$1::uuid AND c.seller_id=$3 AND c.status='connected'
	AND c.marketplaces_status='verified' AND ($4=$3 OR o.seller_id=$4) AND o.pack_id=ANY($5::text[])
	GROUP BY o.site_id,o.seller_id,o.pack_id
	ORDER BY max(o.date_created) DESC, o.pack_id DESC, o.site_id, o.seller_id LIMIT 24`,
		job.OwnerID, job.StoreID, job.ParentSellerID, job.NotificationUserID, packs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p packScope
		if err := rows.Scan(&p.site, &p.seller, &p.pack); err != nil {
			return nil, err
		}
		if child, err := customerSeller(auth, job.NotificationUserID, p.seller, p.site); p.valid() && err == nil && child == p.seller {
			known = append(known, p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Three candidates per queue claim; eight existing attempts cover at
	// most 24 recent local candidates. Never mark an unresolved event done.
	if len(known) == 0 {
		return nil, nil
	}
	start := ((job.Attempt() - 1) * 3) % len(known)
	return known[start:min(start+3, len(known))], nil
}
