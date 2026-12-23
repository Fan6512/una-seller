package meli

import (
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

// A customer interaction belongs to a child/site, not to an inferred
// fulfillment mode. Multiple modes of the same child do not create copies.
type customerNotice struct {
	id, seller, sourceSeller, site, related, status, body, translated, answer, direction string

	created, checked time.Time
}

var customerItemID = regexp.MustCompile(`^CBT[0-9]{1,30}$`)

// Official message payloads quote resource and participant IDs in some
// responses and send numbers in others. Accept both without weakening the
// numeric allowlist applied afterwards.
type notificationID string

func (id *notificationID) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*id = notificationID(value)
		return nil
	}
	var value json.Number
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*id = notificationID(value.String())
	return nil
}

func (id notificationID) String() string { return string(id) }

func customerSeller(auth AuthorizedStore, user, seller, site string) (string, error) {
	if !auth.Verified || !orderNumber(seller) || seller == "0" || !orderSitePattern.MatchString(site) || site == "CBT" {
		return "", notifications.ErrScope
	}
	child := ""
	for _, market := range auth.Markets {
		id := market.UserID.String()
		if market.SiteID != site || !orderNumber(id) || id == "0" ||
			(seller != auth.SellerID && seller != id) {
			continue
		}
		if child != "" && child != id {
			return "", notifications.ErrScope
		}
		child = id
	}
	if child == "" || !notificationChildMatches(auth.SellerID, user, child) {
		return "", notifications.ErrScope
	}
	return child, nil
}

func decodeCustomerNotice(raw json.RawMessage, job notifications.Job, auth AuthorizedStore, checked time.Time) (customerNotice, error) {
	var n customerNotice
	n.id, n.checked = job.ResourceID, checked
	switch job.Topic {
	case "marketplace_questions":
		var q struct {
			ID         json.Number `json:"id"`
			SellerID   json.Number `json:"seller_id"`
			SiteID     string      `json:"site_id"`
			ItemID     string      `json:"item_id"`
			Status     string      `json:"status"`
			Text       string      `json:"text"`
			Translated string      `json:"text_translated"`
			Created    time.Time   `json:"date_created"`
			Hold       bool        `json:"hold"`
			Deleted    bool        `json:"deleted_from_listing"`
			Answer     *struct {
				Status string `json:"status"`
				Text   string `json:"text"`
			} `json:"answer"`
		}
		if json.Unmarshal(raw, &q) != nil || q.ID.String() != n.id || !customerItemID.MatchString(q.ItemID) {
			return n, ErrOrderInvalidResponse
		}
		var err error
		n.seller, err = customerSeller(auth, job.NotificationUserID, q.SellerID.String(), q.SiteID)
		if err != nil {
			return n, err
		}
		n.sourceSeller = q.SellerID.String()
		n.site, n.related, n.status, n.created = q.SiteID, q.ItemID, q.Status, q.Created
		n.body, n.translated = q.Text, q.Translated
		if q.Deleted {
			n.status = "DELETED"
		} else if q.Hold {
			n.status = "ON_HOLD"
		} else if q.Status == "ANSWERED" && q.Answer != nil && q.Answer.Status == "ACTIVE" {
			n.answer = q.Answer.Text
		}
	case messageTopic:
		var p struct {
			Messages []json.RawMessage `json:"messages"`
		}
		if json.Unmarshal(raw, &p) != nil || len(p.Messages) != 1 {
			return n, ErrOrderInvalidResponse
		}
		return decodeCustomerMessage(p.Messages[0], n.id, job, auth, checked, packScope{})
	default:
		return n, notifications.ErrScope
	}
	return validateCustomerNotice(n)
}

func decodeCustomerMessage(raw json.RawMessage, id string, job notifications.Job, auth AuthorizedStore, checked time.Time, scope packScope) (customerNotice, error) {
	n := customerNotice{id: id, checked: checked}
	var msg struct {
		ID         string `json:"id"`
		SiteID     string `json:"site_id"`
		Status     string `json:"status"`
		Text       string `json:"text"`
		Translated string `json:"text_translated"`
		From       struct {
			UserID notificationID `json:"user_id"`
		} `json:"from"`
		To *struct {
			UserID notificationID `json:"user_id"`
		} `json:"to"`
		Date struct {
			Created time.Time `json:"created"`
		} `json:"message_date"`
		Resources []struct {
			ID   notificationID `json:"id"`
			Name string         `json:"name"`
		} `json:"message_resources"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ID != id {
		return n, ErrOrderInvalidResponse
	}
	var seller, pack string
	var singularSeller bool
	for _, resource := range msg.Resources {
		switch resource.Name {
		case "seller", "sellers":
			singularSeller = resource.Name == "seller"
			if seller != "" || !orderNumber(resource.ID.String()) || resource.ID.String() == "0" {
				return n, ErrOrderInvalidResponse
			}
			seller = resource.ID.String()
		case "packs":
			if pack != "" || !orderNumber(resource.ID.String()) || resource.ID.String() == "0" {
				return n, ErrOrderInvalidResponse
			}
			pack = resource.ID.String()
		}
	}
	if seller == "" || pack == "" {
		return n, ErrOrderInvalidResponse
	}
	var err error
	n.seller, err = customerSeller(auth, job.NotificationUserID, seller, msg.SiteID)
	if err != nil {
		return n, err
	}
	from := msg.From.UserID.String()
	var to string
	if msg.To != nil {
		to = msg.To.UserID.String()
		if !orderNumber(to) || to == "0" {
			return n, ErrOrderInvalidResponse
		}
	} else if !singularSeller || seller != n.seller || scope != (packScope{msg.SiteID, n.seller, pack}) {
		// Pack responses may omit the recipient. Require exact child scope.
		return n, notifications.ErrScope
	}
	if !orderNumber(from) || from == "0" {
		return n, ErrOrderInvalidResponse
	}
	isSeller := func(id string) bool { return id == n.seller || id == auth.SellerID }
	for _, market := range auth.Markets {
		id := market.UserID.String()
		if id != n.seller && (id == from || id == to) {
			return n, notifications.ErrScope
		}
	}
	switch {
	case (to == "" || isSeller(to)) && !isSeller(from):
		n.direction = "incoming"
	case isSeller(from) && !isSeller(to):
		n.direction = "outgoing"
	default:
		return n, notifications.ErrScope
	}
	n.sourceSeller = seller
	n.site, n.related, n.status, n.created = msg.SiteID, pack, strings.ToLower(msg.Status), msg.Date.Created
	n.body, n.translated = msg.Text, msg.Translated
	return validateCustomerNotice(n)
}

func validateCustomerNotice(n customerNotice) (customerNotice, error) {
	if n.created.IsZero() || n.status == "" || !ValidOrderStatus(strings.ToLower(n.status)) ||
		len(n.body) > 16384 || len(n.translated) > 16384 || len(n.answer) > 16384 {
		return n, ErrOrderInvalidResponse
	}
	// Unrecognized/non-visible states are retained as metadata, not exposed text.
	switch n.status {
	case "UNANSWERED", "ANSWERED", "CLOSED_UNANSWERED", "available":
	default:
		n.body, n.translated, n.answer = "", "", ""
	}
	return n, nil
}

func (s *Service) prepareCustomerNotification(ctx context.Context, job notifications.Job) (notifications.VerifiedResource, error) {
	ctx = withStoreOperationScope(ctx, job.OwnerID, job.StoreID, job.Topic == messageTopic)
	ctx = backgroundOrderRead(ctx)
	if !notifications.ValidResourceID(job.Topic, job.ResourceID) {
		return notifications.VerifiedResource{}, notifications.ErrScope
	}
	var prefix string
	switch job.Topic {
	case "marketplace_questions":
		prefix = "/marketplace/questions/"
	case messageTopic:
		if !s.cfg.AfterSalesConversationSyncEnabled && !s.cfg.AfterSalesExplicitOpenEnabled {
			// Never fall back to an upstream read with unknown read-receipt behavior.
			return notifications.VerifiedResource{}, &notifications.Deferred{Cause: ErrAfterSalesSyncDisabled, Reason: notifications.DeferMessageSyncDisabled, Delay: time.Minute}
		}
	default:
		return notifications.VerifiedResource{}, notifications.ErrScope
	}
	if job.Topic == messageTopic {
		if err := s.requireStoreMessages(ctx, job.OwnerID, job.StoreID); err != nil {
			return notifications.VerifiedResource{}, notificationAuthError(err)
		}
	}
	auth, err := s.RequireStoreConnection(ctx, job.OwnerID, job.StoreID)
	if err != nil {
		return notifications.VerifiedResource{}, notificationAuthError(err)
	}
	if !notificationStoreMatches(auth, job) {
		return notifications.VerifiedResource{}, notifications.ErrScope
	}
	if job.Topic == messageTopic {
		if s.cfg.AfterSalesExplicitOpenEnabled {
			return s.prepareUnreadHints(ctx, job, auth)
		}
		return s.preparePackNotification(ctx, job, auth)
	}
	checked := time.Now().UTC().Truncate(time.Microsecond)
	var raw json.RawMessage
	status, err := s.orderGET(ctx, auth.AccessToken, prefix+job.ResourceID, &raw)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return notifications.VerifiedResource{}, &notifications.Deferred{Cause: ErrOrderShipmentDenied, Reason: notifications.DeferAuthorization, Delay: time.Minute}
	}
	if err != nil {
		return notifications.VerifiedResource{}, notificationAuthError(err)
	}
	if status != http.StatusOK {
		return notifications.VerifiedResource{}, ErrOrderInvalidResponse
	}
	n, err := decodeCustomerNotice(raw, job, auth, checked)
	if err != nil {
		return notifications.VerifiedResource{}, err
	}
	return notifications.VerifiedResource{
		Topic: job.Topic, ResourceID: n.id, SellerID: n.seller,
		Apply: func(ctx context.Context, tx notifications.LocalWriter) error {
			return writeCustomerNotice(ctx, tx, job, n)
		},
	}, nil
}

func recheckNotificationSiteSeller(ctx context.Context, tx notifications.LocalWriter, job notifications.Job, sourceSeller, child, site string) error {
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT marketplaces FROM app.meli_store_connections
WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
AND marketplaces_status='verified' FOR SHARE`, job.StoreID, job.OwnerID, job.ParentSellerID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return notifications.ErrScope
	}
	if err != nil {
		return err
	}
	var markets []Marketplace
	if json.Unmarshal(raw, &markets) != nil {
		return notifications.ErrScope
	}
	auth := AuthorizedStore{SellerID: job.ParentSellerID, Verified: true, Markets: markets}
	if seller, err := customerSeller(auth, job.NotificationUserID, sourceSeller, site); err != nil || seller != child {
		return notifications.ErrScope
	}
	return nil
}

func writeCustomerNotice(ctx context.Context, tx notifications.LocalWriter, job notifications.Job, n customerNotice) error {
	if err := recheckNotificationSiteSeller(ctx, tx, job, n.sourceSeller, n.seller, n.site); err != nil {
		return err
	}
	return upsertCustomerNotice(ctx, tx, job, n)
}

func upsertCustomerNotice(ctx context.Context, tx notifications.LocalWriter, job notifications.Job, n customerNotice) error {
	tag, err := tx.Exec(ctx, `INSERT INTO app.meli_customer_notifications AS c
(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,
body,translated_body,answer,direction,created_at,checked_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
ON CONFLICT(store_id,site_id,seller_id,topic,resource_id) DO UPDATE SET
related_id=EXCLUDED.related_id,status=EXCLUDED.status,body=EXCLUDED.body,
translated_body=EXCLUDED.translated_body,answer=EXCLUDED.answer,direction=EXCLUDED.direction,
created_at=EXCLUDED.created_at,checked_at=EXCLUDED.checked_at
WHERE c.owner_user_id=EXCLUDED.owner_user_id AND c.parent_seller_id=EXCLUDED.parent_seller_id
AND c.checked_at<=EXCLUDED.checked_at
AND (c.topic<>'marketplace_messages' OR c.related_id=EXCLUDED.related_id)`, job.StoreID, job.OwnerID, job.ParentSellerID, n.seller,
		n.site, job.Topic, n.id, n.related, n.status, n.body, n.translated, n.answer, n.direction, n.created, n.checked)
	if err != nil || tag.RowsAffected() != 0 || job.Topic != messageTopic {
		return err
	}
	var same bool
	err = tx.QueryRow(ctx, `SELECT owner_user_id=$2::uuid AND parent_seller_id=$3 AND related_id IS NOT DISTINCT FROM $7
		FROM app.meli_customer_notifications WHERE store_id=$1::uuid AND site_id=$4 AND seller_id=$5
		AND topic='marketplace_messages' AND resource_id=$6`, job.StoreID, job.OwnerID, job.ParentSellerID,
		n.site, n.seller, n.id, n.related).Scan(&same)
	if err == nil && !same {
		return notifications.ErrScope
	}
	return err
}
