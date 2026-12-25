package meli

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

var ErrInvalidAfterSalesFilter = errors.New("invalid after-sales filter")

type AfterSalesItem struct {
	AfterSalesProduct
	resourceType   string
	parentSellerID string

	CanReadClaimEvidence bool `json:"can_read_claim_evidence,omitempty"`

	ReplyState        string     `json:"reply_state,omitempty"`
	CanReply          bool       `json:"can_reply,omitempty"`
	CanReadClaim      bool       `json:"can_read_claim,omitempty"`
	CanClaimActions   bool       `json:"can_claim_actions,omitempty"`
	Kind              string     `json:"kind"`
	StoreID           string     `json:"store_id"`
	SiteID            string     `json:"site_id"`
	SellerID          string     `json:"seller_id"`
	ResourceID        string     `json:"resource_id"`
	RelatedID         string     `json:"related_id"`
	Status            string     `json:"status"`
	Stage             string     `json:"stage"`
	ClaimType         string     `json:"claim_type"`
	ReasonCode        string     `json:"reason_code"`
	Body              string     `json:"body"`
	TranslatedBody    string     `json:"translated_body"`
	Answer            string     `json:"answer"`
	Direction         string     `json:"direction"`
	CreatedAt         time.Time  `json:"created_at"`
	CheckedAt         time.Time  `json:"checked_at"`
	TimeKind          string     `json:"time_kind"`
	DueAt             *time.Time `json:"due_at,omitempty"`
	DueKind           string     `json:"due_kind"`
	SellerMandatory   bool       `json:"seller_mandatory"`
	ActionResponsible string     `json:"action_responsible"`
	ClaimEvidence     string     `json:"claim_evidence"`
	EvidenceCurrent   bool       `json:"evidence_current"`
}

type AfterSalesPage struct {
	Items       []AfterSalesItem       `json:"items"`
	NextCursor  string                 `json:"next_cursor,omitempty"`
	CanRefresh  bool                   `json:"can_refresh,omitempty"`
	CanOpen     bool                   `json:"can_open,omitempty"`
	UnreadHints []AfterSalesUnreadHint `json:"unread_hints,omitempty"`
}

type afterSalesCursor struct {
	createdAt  time.Time
	storeID    string
	siteID     string
	sellerID   string
	resourceID string
	kind       string
	packID     string
}

func encodeAfterSalesCursor(item AfterSalesItem) string {
	return encodeAfterSalesCursorForPack(item, "")
}

func encodeAfterSalesCursorForPack(item AfterSalesItem, packID string) string {
	raw := item.CreatedAt.UTC().Format(time.RFC3339Nano) + "\n" +
		item.StoreID + "\n" + item.SiteID + "\n" + item.SellerID + "\n" + item.ResourceID + "\n" + item.Kind
	if packID != "" {
		raw += "\n" + packID
	}
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeAfterSalesCursor(raw string) (*afterSalesCursor, error) {
	if raw == "" {
		return nil, nil
	}
	if len(raw) > 512 {
		return nil, ErrInvalidAfterSalesFilter
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, ErrInvalidAfterSalesFilter
	}
	parts := strings.Split(string(decoded), "\n")
	if (len(parts) != 6 && len(parts) != 7) || !validUUID(parts[1]) || !validAfterSalesSiteID(parts[2]) || parts[3] == "" || parts[4] == "" ||
		(parts[5] != "question" && parts[5] != "message" && parts[5] != "claim") {
		return nil, ErrInvalidAfterSalesFilter
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return nil, ErrInvalidAfterSalesFilter
	}
	pack := ""
	if len(parts) == 7 {
		pack = parts[6]
		if parts[5] != "message" || !orderNumber(pack) || pack == "0" {
			return nil, ErrInvalidAfterSalesFilter
		}
	}
	return &afterSalesCursor{createdAt: createdAt, storeID: parts[1], siteID: parts[2], sellerID: parts[3], resourceID: parts[4], kind: parts[5], packID: pack}, nil
}

func validAfterSalesSiteID(siteID string) bool {
	if len(siteID) < 3 || len(siteID) > 8 {
		return false
	}
	for _, r := range siteID {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// ListAfterSales reads only locally persisted, owner-scoped webhook projections.
// It never calls Mercado Libre and does not mark messages or questions as read.
func (s *Service) ListAfterSales(ctx context.Context, owner, storeID, siteID, kind, status string, limit int, cursor string) (AfterSalesPage, error) {
	page, err := s.listAfterSales(ctx, owner, storeID, siteID, kind, status, "", "", limit, cursor)
	if err == nil && s.cfg.AfterSalesExplicitOpenEnabled && kind == "message" && cursor == "" {
		page.UnreadHints, err = s.listAfterSalesUnreadHints(ctx, owner, storeID, siteID)
	}
	return page, err
}

// ListAfterSalesConversation reads only an exact local seller/site/pack slice.
// In particular it never refreshes a pack from the platform or changes read state.
func (s *Service) ListAfterSalesConversation(ctx context.Context, owner, storeID, siteID, sellerID, packID string, limit int, cursor string) (AfterSalesPage, error) {
	if !validUUID(storeID) || !validAfterSalesSiteID(siteID) ||
		!orderNumber(sellerID) || sellerID == "0" || !orderNumber(packID) || packID == "0" {
		return AfterSalesPage{}, ErrInvalidAfterSalesFilter
	}
	page, err := s.listAfterSales(ctx, owner, storeID, siteID, "message", "", sellerID, packID, limit, cursor)
	messageAllowed := err == nil && s.requireStoreMessages(ctx, owner, storeID) == nil
	page.CanRefresh = messageAllowed && s.cfg.AfterSalesConversationSyncEnabled && !s.cfg.AfterSalesExplicitOpenEnabled
	if messageAllowed && s.cfg.AfterSalesExplicitOpenEnabled && s.requireStoreAction(ctx, owner, storeID, storePlatformSideEffect, true) == nil {
		_, proofErr := exactAfterSalesOrderPack(ctx, s.db, owner, storeID, packScope{siteID, sellerID, packID})
		page.CanOpen = proofErr == nil
	}
	return page, err
}

func (s *Service) listAfterSales(ctx context.Context, owner, storeID, siteID, kind, status, sellerID, packID string, limit int, cursor string) (AfterSalesPage, error) {
	storeID = strings.TrimSpace(storeID)
	siteID = strings.TrimSpace(siteID)
	kind = strings.TrimSpace(kind)
	status = strings.TrimSpace(status)
	if storeID != "" && !validUUID(storeID) {
		return AfterSalesPage{}, ErrInvalidAfterSalesFilter
	}
	if siteID != "" && !validAfterSalesSiteID(siteID) {
		return AfterSalesPage{}, ErrInvalidAfterSalesFilter
	}
	if kind != "" && kind != "question" && kind != "message" && kind != "claim" {
		return AfterSalesPage{}, ErrInvalidAfterSalesFilter
	}
	if len(status) > 64 {
		return AfterSalesPage{}, ErrInvalidAfterSalesFilter
	}
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 100 {
		return AfterSalesPage{}, ErrInvalidAfterSalesFilter
	}
	after, err := decodeAfterSalesCursor(cursor)
	if err != nil {
		return AfterSalesPage{}, err
	}
	var afterAt any
	var afterStore, afterSite, afterSeller, afterResource, afterKind string
	if after != nil {
		if after.packID != packID || packID != "" && (after.storeID != storeID || after.siteID != siteID || after.sellerID != sellerID || after.kind != "message") {
			return AfterSalesPage{}, ErrInvalidAfterSalesFilter
		}
		afterAt = after.createdAt
		afterStore = after.storeID
		afterSite = after.siteID
		afterSeller = after.sellerID
		afterResource = after.resourceID
		afterKind = after.kind
	}
	rows, err := s.db.Query(ctx, `
WITH events AS (
    SELECT 'question'::text AS kind, owner_user_id, store_id::text AS store_id, site_id, seller_id,parent_seller_id,
           resource_id, COALESCE(related_id,'') AS related_id, COALESCE(status,'') AS status,
           ''::text AS stage, ''::text AS claim_type, ''::text AS reason_code, COALESCE(body,'') AS body, COALESCE(translated_body,'') AS translated_body,
           COALESCE(answer,'') AS answer, COALESCE(direction,'') AS direction,
           created_at, checked_at, 'created'::text AS time_kind, NULL::timestamptz AS due_at, ''::text AS due_kind,
           false AS seller_mandatory, ''::text AS action_responsible,
           ''::text AS claim_evidence, false AS evidence_current, ''::text AS resource_type
    FROM app.meli_customer_notifications
    WHERE topic='marketplace_questions'
    UNION ALL
    SELECT 'message'::text, owner_user_id, store_id::text, site_id, seller_id,parent_seller_id,
           resource_id, COALESCE(related_id,''), COALESCE(status,''), ''::text, ''::text, ''::text,
           COALESCE(body,''), COALESCE(translated_body,''), COALESCE(answer,''),
           COALESCE(direction,''), created_at, checked_at, 'created'::text, NULL::timestamptz, ''::text,
           false, ''::text, ''::text, false, ''::text
    FROM app.meli_customer_notifications
    WHERE topic='marketplace_messages'
    UNION ALL
    SELECT 'claim'::text, owner_user_id, store_id::text, site_id, seller_id,parent_seller_id,
           claim_id, COALESCE(related_id,''), COALESCE(status,''), COALESCE(stage,''), COALESCE(claim_type,''), COALESCE(reason_code,''),
           ''::text, ''::text, ''::text, ''::text,
           COALESCE(last_updated,checked_at), checked_at, 'updated'::text, `+claimDueSQL+`, CASE WHEN `+claimDueSQL+` IS NULL THEN '' WHEN n.due_at IS NOT NULL THEN 'resource' ELSE 'detail' END,
           COALESCE(seller_mandatory,false), COALESCE(action_responsible,''),
           COALESCE(claim_evidence,'unknown'),
           claim_evidence_checked_at IS NOT NULL AND claim_evidence_checked_at=checked_at,resource_type
    FROM app.meli_claim_notifications n
)
SELECT kind,store_id,site_id,seller_id,parent_seller_id,resource_id,related_id,status,stage,claim_type,reason_code,body,translated_body,answer,direction,
       created_at,checked_at,time_kind,due_at,due_kind,seller_mandatory,action_responsible,claim_evidence,evidence_current,resource_type,
 COALESCE((SELECT a.state FROM app.after_sales_replies a
 WHERE a.owner_user_id=e.owner_user_id AND a.store_id=e.store_id::uuid AND a.site_id=e.site_id AND a.seller_id=e.seller_id AND a.kind=e.kind
 AND a.conversation_id=CASE WHEN e.kind='message' THEN e.related_id ELSE e.resource_id END
 AND (a.revision=e.resource_id OR a.state IN ('unknown','reserved','verifying'))
 ORDER BY (a.state IN ('unknown','reserved','verifying')) DESC,a.created_at DESC LIMIT 1),''),
 COALESCE((SELECT c.operations_enabled AND NOT c.read_only_protection AND (e.kind<>'message' OR c.messages_enabled) FROM app.meli_store_connections c WHERE c.owner_user_id=e.owner_user_id AND c.id=e.store_id::uuid),false),
 COALESCE((SELECT c.operations_enabled AND c.status='connected' AND c.marketplaces_status='verified' AND c.seller_id=e.parent_seller_id AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'site_id'=e.site_id AND m->>'user_id'=e.seller_id) AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'user_id'=e.seller_id AND m->>'site_id' IS DISTINCT FROM e.site_id) FROM app.meli_store_connections c WHERE c.owner_user_id=e.owner_user_id AND c.id=e.store_id::uuid),false)
FROM events e
WHERE owner_user_id=$1::uuid
  AND ($2='' OR store_id=$2)
  AND ($3='' OR site_id=$3)
  AND ($4='' OR kind=$4)
  AND ($5='' OR status=$5)
  AND ($13='' OR (kind='message' AND seller_id=$13 AND related_id=$14))
  AND ($6::timestamptz IS NULL OR (created_at,store_id,site_id,seller_id,resource_id,kind) < ($6::timestamptz,$7::text,$8::text,$9::text,$10::text,$11::text))
ORDER BY created_at DESC,store_id DESC,site_id DESC,seller_id DESC,resource_id DESC,kind DESC
LIMIT $12`, owner, storeID, siteID, kind, status, afterAt, afterStore, afterSite, afterSeller, afterResource, afterKind, limit+1, sellerID, packID)
	if err != nil {
		return AfterSalesPage{}, err
	}
	defer rows.Close()
	items := make([]AfterSalesItem, 0, limit+1)
	for rows.Next() {
		var item AfterSalesItem
		var allowed, evidenceAllowed bool
		if err := rows.Scan(&item.Kind, &item.StoreID, &item.SiteID, &item.SellerID, &item.parentSellerID, &item.ResourceID, &item.RelatedID,
			&item.Status, &item.Stage, &item.ClaimType, &item.ReasonCode, &item.Body, &item.TranslatedBody, &item.Answer, &item.Direction,
			&item.CreatedAt, &item.CheckedAt, &item.TimeKind, &item.DueAt, &item.DueKind, &item.SellerMandatory, &item.ActionResponsible,
			&item.ClaimEvidence, &item.EvidenceCurrent, &item.resourceType, &item.ReplyState, &allowed, &evidenceAllowed); err != nil {
			return AfterSalesPage{}, err
		}
		item.CanReadClaimEvidence = item.Kind == "claim" && s.cfg.AfterSalesClaimMessagesEnabled && evidenceAllowed
		item.CanReadClaim = item.Kind == "claim" && s.cfg.AfterSalesClaimMessagesEnabled
		item.CanClaimActions = item.Kind == "claim" && s.cfg.AfterSalesClaimActionsEnabled
		item.CanReply = item.Kind == "question" && s.cfg.AfterSalesAnswersEnabled && item.Status == "UNANSWERED" && item.Answer == "" && item.Body != ""
		if packID != "" && after == nil && len(items) == 0 && item.Direction == "incoming" && item.Status == "available" && item.Body != "" {
			item.CanReply = s.cfg.AfterSalesPackRepliesEnabled && s.cfg.AfterSalesConversationSyncEnabled && !s.cfg.AfterSalesExplicitOpenEnabled
		}
		if !allowed {
			item.CanReadClaim = false
			item.CanClaimActions = false
			item.CanReply = false
		}
		if item.ReplyState != "" {
			item.CanReply = false
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return AfterSalesPage{}, err
	}
	page := AfterSalesPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		page.NextCursor = encodeAfterSalesCursorForPack(page.Items[len(page.Items)-1], packID)
	}
	rows.Close()
	targets := make([]afterSalesProductTarget, 0, len(page.Items))
	for i, item := range page.Items {
		if relation := afterSalesProductRelation(item.Kind, item.resourceType); relation != "" {
			targets = append(targets, afterSalesProductTarget{i, item.StoreID, item.SiteID, item.parentSellerID, item.SellerID, relation, item.RelatedID})
		}
	}
	products, err := s.afterSalesProducts(ctx, owner, targets)
	if err != nil {
		return AfterSalesPage{}, err
	}
	for i := range page.Items {
		page.Items[i].AfterSalesProduct = products[i]
	}
	return page, nil
}
