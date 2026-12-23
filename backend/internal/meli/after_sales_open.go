package meli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/jackc/pgx/v5"
)

var (
	ErrAfterSalesOpenNotDispatched = errors.New("after-sales conversation GET not dispatched")
	ErrAfterSalesOpenUnknown       = errors.New("after-sales conversation read outcome unknown")
)

// Set the boundary only when net/http enters the restricted one-shot
// transport. Local admission, pacing, advisory locks and cooldowns happen
// before this point. Once attempted, even errors without response headers
// cannot prove that the platform did not read/mark the conversation.
type afterSalesOpenTransport struct {
	next      http.RoundTripper
	attempted *atomic.Bool
}

func (t afterSalesOpenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.attempted.Store(true)
	return t.next.RoundTrip(req)
}

// A parent-token pack read has no child seller in its URL. Require an
// unambiguous locally synchronized order pack before sending any request.
func exactAfterSalesOrderPack(ctx context.Context, q notifications.LocalWriter, owner, store string, p packScope) (string, error) {
	if !validUUID(owner) || !validUUID(store) || !p.valid() {
		return "", ErrInvalidAfterSalesFilter
	}
	var parent string
	err := q.QueryRow(ctx, `SELECT c.seller_id
	FROM app.meli_store_connections c
	WHERE c.id=$2::uuid AND c.owner_user_id=$1::uuid
	AND c.status='connected' AND c.marketplaces_status='verified'
	AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'user_id'=$4 AND m->>'site_id'=$3)
	AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'user_id'=$4 AND m->>'site_id' IS DISTINCT FROM $3)
	AND EXISTS (SELECT 1 FROM app.meli_orders o WHERE o.store_id=c.id
		AND o.site_id=$3 AND o.seller_id=$4 AND o.pack_id=$5)
	AND NOT EXISTS (SELECT 1 FROM app.meli_orders o WHERE o.store_id=c.id AND o.pack_id=$5
		AND (o.site_id<>$3 OR o.seller_id<>$4))`,
		owner, store, p.site, p.seller, p.pack).Scan(&parent)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrSiteNotAuthorized
	}
	return parent, err
}

// OpenAfterSalesConversation is exclusively an explicit user action. The
// documented CBT endpoint may mark platform messages read, including when
// the response is lost. Never call this from a background worker or retry it
// automatically. Read at most one page per action and never enable replies.
func (s *Service) OpenAfterSalesConversation(ctx context.Context, owner, store, site, seller, pack string) (result AfterSalesRefreshResult, err error) {
	ctx = withStoreActionScope(ctx, owner, store, storePlatformSideEffect, true)
	var attempted atomic.Bool
	defer func() {
		if err == nil {
			return
		}
		if attempted.Load() {
			err = errors.Join(ErrAfterSalesOpenUnknown, err)
		} else {
			err = errors.Join(ErrAfterSalesOpenNotDispatched, err)
		}
	}()
	if !s.cfg.AfterSalesExplicitOpenEnabled {
		return AfterSalesRefreshResult{}, ErrAfterSalesSyncDisabled
	}
	p := packScope{site, seller, pack}
	if !validUUID(owner) || !validUUID(store) || !p.valid() {
		return AfterSalesRefreshResult{}, ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(ctx, 11*time.Second)
	defer cancel()
	parent, err := exactAfterSalesOrderPack(ctx, s.db, owner, store, p)
	if err != nil {
		return AfterSalesRefreshResult{}, err
	}
	if err := s.requireStoreAction(ctx, owner, store, storePlatformSideEffect, true); err != nil {
		return AfterSalesRefreshResult{}, err
	}
	auth, err := s.RequireStoreConnection(ctx, owner, store)
	if err != nil {
		return AfterSalesRefreshResult{}, err
	}
	child, err := customerSeller(auth, seller, seller, site)
	if err != nil || child != seller || auth.SellerID != parent {
		return AfterSalesRefreshResult{}, notifications.ErrScope
	}

	// Reuse the existing origin-restricted, fresh HTTP/1 client to avoid
	// transparent retries or redirects of this side-effecting GET.
	var client *http.Client
	if s.apiURL == apiEndpoint {
		client, err = newCopyWorkerOfficialClient(s.apiURL)
	} else {
		client, err = newCopyWorkerOneShotClient(s.apiURL)
	}
	if err != nil {
		return AfterSalesRefreshResult{}, err
	}
	client.Transport = afterSalesOpenTransport{next: client.Transport, attempted: &attempted}
	job := notifications.Job{OwnerID: owner, StoreID: store, ParentSellerID: parent, NotificationUserID: seller, Topic: messageTopic}
	started := time.Now().UTC().Truncate(time.Microsecond)
	var page packMessagePage
	status, err := s.orderGETWithClient(ctx, client, auth.AccessToken, "/marketplace/messages/packs/"+pack+"?limit=30&offset=0", &page)
	if err != nil {
		return AfterSalesRefreshResult{}, err
	}
	if status != http.StatusOK || page.Paging == nil || page.Paging.Offset == nil || page.Paging.Total == nil ||
		page.Paging.Limit == nil || page.Messages == nil {
		return AfterSalesRefreshResult{}, ErrOrderInvalidResponse
	}
	limit, total := *page.Paging.Limit, *page.Paging.Total
	if *page.Paging.Offset != 0 || limit < 1 || limit > packMessagePageSize || total < 0 ||
		len(*page.Messages) != min(limit, total) {
		return AfterSalesRefreshResult{}, ErrOrderInvalidResponse
	}
	// CBT examples need not include conversation_status.path. If present,
	// reject explicit contradiction rather than silently trusting the URL.
	if len(page.Conversation) > 0 {
		var conversation struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(page.Conversation, &conversation) != nil {
			return AfterSalesRefreshResult{}, ErrOrderInvalidResponse
		}
		path := conversation.Path
		if path != "" && path != "/packs/"+pack && path != "/packs/"+pack+"/seller/"+seller &&
			path != "/packs/"+pack+"/sellers/"+seller && path != "/packs/"+pack+"/seller/"+parent &&
			path != "/packs/"+pack+"/sellers/"+parent {
			return AfterSalesRefreshResult{}, notifications.ErrScope
		}
	}
	// Every body must independently prove the exact pack, site, seller and participant.
	seen := make(map[string]bool)
	var notices []customerNotice
	for _, raw := range *page.Messages {
		var id struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &id) != nil || !notifications.ValidResourceID(messageTopic, id.ID) || seen[id.ID] {
			return AfterSalesRefreshResult{}, ErrOrderInvalidResponse
		}
		seen[id.ID] = true
		n, err := decodeCustomerMessage(raw, id.ID, job, auth, started, p)
		if err != nil {
			return AfterSalesRefreshResult{}, err
		}
		if n.site != site || n.seller != seller || n.related != pack {
			return AfterSalesRefreshResult{}, notifications.ErrScope
		}
		notices = append(notices, n)
	}
	if err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := recheckNotificationSiteSeller(ctx, tx, job, seller, seller, site); err != nil {
			return err
		}
		current, err := exactAfterSalesOrderPack(ctx, tx, owner, store, p)
		if err != nil || current != parent {
			return notifications.ErrScope
		}
		if err := applyPackMessages(ctx, tx, job, p, notices); err != nil {
			return err
		}
		if len(notices) == total {
			// A complete user-open acknowledges only earlier local hints.
			// Preserve newer observations and never infer a platform unread zero.
			_, err := tx.Exec(ctx, `UPDATE app.meli_after_sales_unread_hints SET handled_at=$6
			WHERE owner_user_id=$1::uuid AND store_id=$2::uuid AND site_id=$3 AND seller_id=$4 AND pack_id=$5
			AND parent_seller_id=$7 AND observed_at<=$6 AND (handled_at IS NULL OR handled_at<$6)`,
				owner, store, site, seller, pack, started, parent)
			return err
		}
		return nil
	}); err != nil {
		return AfterSalesRefreshResult{}, err
	}
	return AfterSalesRefreshResult{Status: "refreshed", HistoryPartial: len(notices) < total}, nil
}
