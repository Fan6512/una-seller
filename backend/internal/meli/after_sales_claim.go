package meli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/jackc/pgx/v5"
)

type AfterSalesTarget struct {
	Store    string `json:"store_id"`
	Site     string `json:"site_id"`
	Seller   string `json:"seller_id"`
	Resource string `json:"resource_id"`
}

type claimMessage struct {
	Sender      string    `json:"sender_role"`
	Receiver    string    `json:"receiver_role"`
	Body        string    `json:"message"`
	Translation string    `json:"translated_message"`
	Created     time.Time `json:"date_created"`
	Status      string    `json:"status"`
	Stage       string    `json:"stage"`
	Moderation  struct {
		Status string `json:"status"`
	} `json:"message_moderation"`
}

type ClaimThread struct {
	ReplyState string `json:"reply_state,omitempty"`
	CanReply   bool   `json:"can_reply,omitempty"`
	parent     string
	checked    time.Time
	turn       string
	Messages   []claimMessage `json:"messages"`
	SellerRole string         `json:"seller_role"`
	Receiver   string         `json:"receiver_role,omitempty"`
	Revision   string         `json:"revision"`
}

func (t AfterSalesTarget) valid(owner, topic string) bool {
	return validUUID(owner) && validUUID(t.Store) && validAfterSalesSiteID(t.Site) && t.Site != "" && t.Site != "CBT" && orderNumber(t.Seller) && t.Seller != "0" && notifications.ValidResourceID(topic, t.Resource)
}

func (s *Service) ClaimMessages(ctx context.Context, owner string, t AfterSalesTarget) (ClaimThread, error) {
	if !t.valid(owner, "marketplace_claims") {
		return ClaimThread{}, ErrInvalidAfterSalesFilter
	}
	if !s.cfg.AfterSalesClaimMessagesEnabled {
		return ClaimThread{}, ErrAfterSalesSyncDisabled
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var parent string
	var checked time.Time
	err := s.db.QueryRow(ctx, `SELECT parent_seller_id,checked_at FROM app.meli_claim_notifications WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5`, owner, t.Store, t.Site, t.Seller, t.Resource).Scan(&parent, &checked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ClaimThread{}, ErrSiteNotAuthorized
	}
	if err != nil {
		return ClaimThread{}, err
	}
	auth, err := s.RequireStoreConnection(ctx, owner, t.Store)
	if err != nil {
		return ClaimThread{}, err
	}
	job := notifications.Job{OwnerID: owner, StoreID: t.Store, ParentSellerID: parent, NotificationUserID: t.Seller, Topic: "marketplace_claims", ResourceID: t.Resource}
	child, err := customerSeller(auth, t.Seller, t.Seller, t.Site)
	if err != nil || child != t.Seller || auth.SellerID != parent {
		return ClaimThread{}, notifications.ErrScope
	}
	path := "/marketplace/v2/claims/" + t.Resource
	var raw json.RawMessage
	status, err := s.orderGET(ctx, auth.AccessToken, path, &raw)
	if err != nil {
		return ClaimThread{}, err
	}
	n, err := decodeMarketplaceStatusNotice(raw, job, auth, time.Now())
	if status != 200 || err != nil || n.seller != t.Seller || n.site != t.Site || n.claim.sellerRoleCount != 1 {
		return ClaimThread{}, notifications.ErrScope
	}
	result := ClaimThread{SellerRole: n.claim.sellerRole, parent: parent, checked: checked}
	status, err = s.orderGET(ctx, auth.AccessToken, path+"/messages", &result.Messages)
	if err != nil {
		return ClaimThread{}, err
	}
	if status != 200 || result.Messages == nil {
		return ClaimThread{}, ErrOrderInvalidResponse
	}
	// Keep only messages addressed to or sent by the uniquely verified seller.
	// The upstream claim-level scope alone is not proof of per-message visibility.
	visible := result.Messages[:0]
	knownRole := func(role string) bool {
		return role == result.SellerRole || role == "mediator" ||
			(n.claim.otherRoleCount == 1 && role == n.claim.otherRole)
	}
	for _, m := range result.Messages {
		if m.Created.IsZero() || m.Sender == "" || m.Receiver == "" || m.Sender == m.Receiver {
			return ClaimThread{}, ErrOrderInvalidResponse
		}
		if !knownRole(m.Sender) || !knownRole(m.Receiver) ||
			(m.Sender != result.SellerRole && m.Receiver != result.SellerRole) {
			continue
		}
		if m.Status != "available" || m.Moderation.Status != "clean" {
			m.Body, m.Translation = "", ""
		}
		visible = append(visible, m)
	}
	result.Messages = visible
	if n.status == "opened" && n.claim.actionsKnown && n.claim.otherRoleCount == 1 && n.claim.otherRole != "" {
		role := ""
		switch n.stage {
		case "claim":
			role = n.claim.otherRole
		case "dispute":
			if n.mediatorCount == 1 && n.mediatorID != "" && n.mediatorID != n.otherID {
				role = "mediator"
			}
		}
		if role != "" && strings.Contains(","+n.actions+",", ",send_message_to_"+role+",") {
			result.Receiver = role
		}
	}
	if err := recheckNotificationSiteSeller(ctx, s.db, job, n.sourceSeller, t.Seller, t.Site); err != nil {
		return ClaimThread{}, err
	}
	result.turn = claimReplyTurn(result.Messages, n.stage, result.SellerRole, result.Receiver)
	result.CanReply = result.turn != "" && s.cfg.AfterSalesClaimRepliesEnabled
	snapshot, err := json.Marshal(struct {
		Stage, Seller, Other, Mediator, Actions, Related string
		Updated, Checked                                 time.Time
		Thread                                           ClaimThread
	}{n.stage, n.sourceSeller, n.otherID, n.mediatorID, n.actions, n.related, n.updated, checked, result})
	if err != nil {
		return ClaimThread{}, err
	}
	result.Revision = fmt.Sprintf("%x", sha256.Sum256(snapshot))
	err = s.db.QueryRow(ctx, `SELECT COALESCE((SELECT state FROM app.after_sales_replies
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND kind='claim' AND conversation_id=$5
 AND (revision=$6 OR state IN ('reserved','verifying','unknown'))
 ORDER BY (state IN ('reserved','verifying','unknown')) DESC LIMIT 1),'')`, owner, t.Store, t.Site, t.Seller, t.Resource, result.turn).Scan(&result.ReplyState)
	if err != nil {
		return ClaimThread{}, err
	}
	if result.ReplyState != "" && result.ReplyState != "rejected" {
		result.CanReply = false
	}
	return result, nil
}

// Do not use a message from an earlier claim phase to authorize a new reply.
func claimReplyTurn(messages []claimMessage, stage, sellerRole, receiver string) string {
	if receiver == "" || (stage != "claim" && stage != "dispute") {
		return ""
	}
	var latest claimMessage
	tied := false
	for _, m := range messages {
		if m.Created.After(latest.Created) {
			latest, tied = m, false
		} else if m.Created.Equal(latest.Created) {
			tied = true
		}
	}
	if !tied && latest.Stage == stage && strings.TrimSpace(latest.Body) != "" &&
		latest.Receiver == sellerRole && latest.Sender == receiver {
		return latest.Created.UTC().Format(time.RFC3339Nano)
	}
	return ""
}
