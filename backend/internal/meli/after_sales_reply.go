package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/jackc/pgx/v5"
)

var (
	ErrReplyUnknown            = errors.New("after-sales reply outcome unknown or already reserved")
	ErrClaimReplyRejected      = errors.New("claim reply explicitly rejected upstream")
	ErrReplyTranslationPending = errors.New("after-sales reply history has pending translation")
)

func replyHash(text string) []byte {
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))))
	return sum[:]
}

// ReplyDraftEvidence matches a locally retained attempted draft to its exact
// persisted receipt. It is optional on explicit reads; never a send permission.
type ReplyDraftEvidence struct {
	Revision    string `json:"revision"`
	ContentHash string `json:"content_hash"`
}

func (e ReplyDraftEvidence) decoded(kind string) ([]byte, bool) {
	if len(e.ContentHash) != 64 || (kind == "claim" && len(e.Revision) != 64) {
		return nil, false
	}
	if kind == "claim" {
		if _, err := hex.DecodeString(e.Revision); err != nil {
			return nil, false
		}
	} else if (kind != "question" && kind != "message") || !notifications.ValidResourceID(map[string]string{"question": "marketplace_questions", "message": messageTopic}[kind], e.Revision) {
		return nil, false
	}
	b, err := hex.DecodeString(e.ContentHash)
	return b, err == nil
}

type AfterSalesReply struct {
	checkReason       string
	sourceHash        []byte
	manualCheck       bool
	checkLeaseUntil   *time.Time
	claimRetryAttempt int64
	AfterSalesTarget
	Kind      string    `json:"kind"`
	Text      string    `json:"text"`
	Confirmed bool      `json:"confirmed"`
	Checked   time.Time `json:"checked_at"`
	Revision  string    `json:"revision"`
	Receiver  string    `json:"receiver_role"`
}

func (s *Service) ReplyAfterSales(ctx context.Context, owner string, r AfterSalesReply) error {
	ctx = withStoreActionScope(ctx, owner, r.Store, storePlatformSideEffect, r.Kind == "message")
	if !r.Confirmed || strings.TrimSpace(r.Text) == "" || strings.ContainsRune(r.Text, 0) || strings.ContainsRune(r.Text, utf8.RuneError) || utf8.RuneCountInString(r.Text) > 2000 {
		return ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	if r.Kind == "claim" {
		if !r.valid(owner, "marketplace_claims") || len(r.Revision) != 64 || r.Receiver == "" {
			return ErrInvalidAfterSalesFilter
		}
		if !s.cfg.AfterSalesClaimRepliesEnabled {
			return ErrAfterSalesSyncDisabled
		}
		r.sourceHash = replyHash(r.Revision)
		var blocked bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.after_sales_replies WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND kind='claim' AND conversation_id=$5 AND (state IN ('reserved','unknown','verifying') OR (state='accepted' AND source_hash=$6)))`, owner, r.Store, r.Site, r.Seller, r.Resource, r.sourceHash).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return ErrReplyUnknown
		}
		thread, err := s.ClaimMessages(ctx, owner, r.AfterSalesTarget)
		if err != nil {
			return err
		}
		if !thread.CanReply || thread.Revision != r.Revision || thread.Receiver != r.Receiver {
			return ErrAfterSalesHistoryChanged
		}
		auth, err := s.RequireStoreConnection(ctx, owner, r.Store)
		if err != nil {
			return err
		}
		if auth.SellerID != thread.parent {
			return notifications.ErrScope
		}
		r.Checked = thread.checked
		r.claimRetryAttempt = thread.retryAttempt
		return s.dispatchReply(ctx, owner, r, auth, r.Resource, thread.turn, "/marketplace/v2/claims/"+r.Resource+"/actions/send-message", map[string]string{"receiver_role": thread.Receiver, "message": r.Text},
			func(_ context.Context, resp *http.Response) string {
				// Claim messages document a 201 response with this literal receipt.
				// Do not issue another GET here: claim-message reads may affect read state.
				if verifiedClaimReceipt(resp.StatusCode, resp.Body) {
					return ""
				}
				return "claim_unverified"
			})
	}
	if r.Revision != "" || r.Receiver != "" {
		return ErrInvalidAfterSalesFilter
	}
	topic, enabled := "marketplace_questions", s.cfg.AfterSalesAnswersEnabled
	if r.Kind == "message" {
		topic, enabled = messageTopic, s.cfg.AfterSalesPackRepliesEnabled && s.cfg.AfterSalesConversationSyncEnabled && !s.cfg.AfterSalesExplicitOpenEnabled
	} else if r.Kind != "question" {
		return ErrInvalidAfterSalesFilter
	}
	if !r.valid(owner, topic) || r.Checked.IsZero() {
		return ErrInvalidAfterSalesFilter
	}
	if !enabled {
		return ErrAfterSalesSyncDisabled
	}
	var parent, related, body string
	err := s.db.QueryRow(ctx, `SELECT parent_seller_id,related_id,body FROM app.meli_customer_notifications
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND resource_id=$5 AND checked_at=$6
 AND topic=$7 AND body<>'' AND ((topic='marketplace_questions' AND status='UNANSWERED' AND answer='')
 OR (topic='marketplace_messages' AND status='available' AND direction='incoming'))`, owner, r.Store, r.Site, r.Seller, r.Resource, r.Checked, topic).Scan(&parent, &related, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSiteNotAuthorized
	}
	if err != nil {
		return err
	}
	auth, err := s.RequireStoreConnection(ctx, owner, r.Store)
	if err != nil {
		return err
	}
	job := notifications.Job{OwnerID: owner, StoreID: r.Store, NotificationUserID: r.Seller, ParentSellerID: parent, Topic: topic, ResourceID: r.Resource}
	if auth.SellerID != parent {
		return notifications.ErrScope
	}
	if err = recheckNotificationSiteSeller(ctx, s.db, job, r.Seller, r.Seller, r.Site); err != nil {
		return err
	}
	if topic == messageTopic {
		scope := packScope{r.Site, r.Seller, related}
		if !scope.valid() {
			return ErrInvalidAfterSalesFilter
		}
		reader, err := s.newPackMessageReader(job, auth, scope)
		if err != nil {
			return err
		}
		notices, err := reader.replyPage(ctx, packReplyLimit)
		if err != nil {
			return err
		}
		// No ordering guarantee. Never infer the last buyer turn from a partial pack.
		if len(notices) == 0 {
			return ErrAfterSalesHistoryChanged
		}
		latest := notices[0]
		for _, n := range notices[1:] {
			if n.created.After(latest.created) {
				latest = n
			}
		}
		for _, n := range notices {
			if n.id != latest.id && n.created.Equal(latest.created) {
				return ErrAfterSalesHistoryChanged
			}
		}
		if latest.id != r.Resource || latest.direction != "incoming" || latest.status != "available" || latest.body != body {
			return ErrAfterSalesHistoryChanged
		}
		for _, n := range notices {
			if n.status == "pending_translation" {
				return ErrReplyTranslationPending
			}
		}
		// Older identical replies are valid history. Receipt matching counts
		// only outgoing messages after the unique latest incoming anchor.
		r.sourceHash = packFingerprint(notices)
		return s.dispatchReply(ctx, owner, r, auth, related, r.Resource, "/marketplace/messages/packs/"+related, map[string]string{"text": r.Text},
			func(verifyCtx context.Context, _ *http.Response) string {
				// This GET explicitly uses mark_as_read=false. A newly observed
				// outgoing message is the only success evidence for this endpoint.
				return s.verifiedPackReply(verifyCtx, job, auth, scope, r.sourceHash, replyHash(r.Text))
			})
	}
	var raw json.RawMessage
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/questions/"+r.Resource, &raw)
	if err != nil {
		return err
	}
	var q struct {
		Hold    *bool           `json:"hold"`
		Deleted *bool           `json:"deleted_from_listing"`
		Answer  json.RawMessage `json:"answer"`
	}
	n, err := decodeCustomerNotice(raw, job, auth, time.Now())
	if status != 200 || err != nil || n.seller != r.Seller || n.site != r.Site || n.related != related || n.body != body || n.status != "UNANSWERED" ||
		json.Unmarshal(raw, &q) != nil || q.Hold == nil || *q.Hold || q.Deleted == nil || *q.Deleted || (len(q.Answer) > 0 && string(q.Answer) != "null") {
		return ErrAfterSalesHistoryChanged
	}
	r.sourceHash = replyHash(related + "\x00" + body)
	return s.dispatchReply(ctx, owner, r, auth, r.Resource, r.Resource, "/marketplace/answers", map[string]any{"question_id": json.Number(r.Resource), "text": r.Text},
		func(verifyCtx context.Context, _ *http.Response) string {
			// The POST example's id is not the question id and its receipt omits site_id.
			// Always reconcile the exact original question resource before accepting.
			// This GET is read-only and never authorizes another POST.
			return s.verifiedQuestionReplyReadback(verifyCtx, auth, job, r, r.sourceHash, replyHash(r.Text))
		})
}

// Only this method crosses the write boundary. Never replay a POST after
// transport failure, redirect, crash, or loss of the local acknowledgement.
func (s *Service) dispatchReply(ctx context.Context, owner string, r AfterSalesReply, auth AuthorizedStore, conversation, revision, path string, payload any, verify func(context.Context, *http.Response) string) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiURL+path, bytes.NewReader(data))
	if err != nil {
		return ErrInvalidAfterSalesFilter
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+auth.AccessToken)
	client := *s.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var attempt int64
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		job := notifications.Job{OwnerID: owner, StoreID: r.Store, ParentSellerID: auth.SellerID, NotificationUserID: r.Seller}
		if err := recheckNotificationSiteSeller(ctx, tx, job, r.Seller, r.Seller, r.Site); err != nil {
			return err
		}
		if err := checkLockedStoreAction(ctx, tx, owner, r.Store, storePlatformSideEffect, r.Kind == "message"); err != nil {
			return err
		}
		var current bool
		var lockErr error
		if r.Kind == "claim" {
			lockErr = tx.QueryRow(ctx, `SELECT true FROM app.meli_claim_notifications WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5 AND checked_at=$6 AND parent_seller_id=$7 FOR UPDATE`, owner, r.Store, r.Site, r.Seller, r.Resource, r.Checked, auth.SellerID).Scan(&current)
		} else {
			lockErr = tx.QueryRow(ctx, `SELECT true FROM app.meli_customer_notifications WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND resource_id=$5 AND checked_at=$6 AND (($7='question' AND topic='marketplace_questions' AND status='UNANSWERED' AND answer='') OR ($7='message' AND topic='marketplace_messages' AND related_id=$8 AND direction='incoming' AND status='available'
 AND NOT EXISTS(SELECT 1 FROM app.meli_customer_notifications newer WHERE newer.store_id=$1 AND newer.owner_user_id=$2 AND newer.site_id=$3 AND newer.seller_id=$4 AND newer.topic='marketplace_messages' AND newer.related_id=$8 AND newer.resource_id<>$5 AND newer.created_at>=meli_customer_notifications.created_at))) FOR UPDATE`, r.Store, owner, r.Site, r.Seller, r.Resource, r.Checked, r.Kind, conversation).Scan(&current)
		}
		if errors.Is(lockErr, pgx.ErrNoRows) {
			return ErrAfterSalesHistoryChanged
		}
		if lockErr != nil {
			return lockErr
		}
		args := []any{r.Store, owner, r.Site, r.Seller, r.Kind, conversation, revision, auth.accessCipher, replyHash(r.Text), r.sourceHash}

		if r.claimRetryAttempt == 1 && r.Kind == "claim" {
			// Fresh, user-confirmed retry of a provable no-write result only.
			// The claim lock above serializes reservations even across turns.
			err := tx.QueryRow(ctx, `UPDATE app.after_sales_replies a SET state='reserved', attempt=2,
 content_hash=$9,source_hash=$10,retry_at=now()+interval '1 minute',check_reason=NULL
 WHERE a.store_id=$1 AND a.owner_user_id=$2 AND a.site_id=$3 AND a.seller_id=$4 AND a.kind=$5
 AND a.conversation_id=$6 AND a.revision=$7 AND a.state='rejected' AND a.attempt=1
 AND a.check_reason IN ('claim_auth_denied','claim_policy_denied')
 AND EXISTS(SELECT 1 FROM app.meli_store_connections c WHERE c.id=$1 AND c.owner_user_id=$2
 AND c.access_token_ciphertext=$8 AND c.access_token_expires_at>now())
 AND NOT EXISTS(SELECT 1 FROM app.after_sales_replies b WHERE b.store_id=$1 AND b.site_id=$3
 AND b.seller_id=$4 AND b.kind=$5 AND b.conversation_id=$6 AND b.state IN ('reserved','verifying','unknown'))
 RETURNING a.attempt`, args...).Scan(&attempt)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrReplyUnknown
			}
			return err
		}
		err := tx.QueryRow(ctx, `INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state,content_hash,source_hash,retry_at)
 SELECT id,owner_user_id,$3,$4,$5,$6,$7,'reserved',$9,$10,now()+interval '1 minute' FROM app.meli_store_connections
 WHERE id=$1 AND owner_user_id=$2 AND access_token_ciphertext=$8 AND access_token_expires_at>now()
 ON CONFLICT DO NOTHING RETURNING attempt`, args...).Scan(&attempt)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return ErrReplyUnknown
	})
	if err != nil {
		return err
	}
	resp, postErr := client.Do(req)
	state := "unknown"
	r.checkReason = "post_transport"
	if postErr == nil {
		defer resp.Body.Close()
		r.checkReason = "post_http"
		if r.Kind == "claim" {
			if reason := claimNoWriteRejection(resp.StatusCode, resp.Body); reason != "" {
				r.checkReason = reason
				return s.finishReply(ctx, owner, r, conversation, revision, attempt, 0, "rejected")
			}
		}
		if resp.StatusCode == 200 || resp.StatusCode == 201 || resp.StatusCode == 202 {
			if _, err = s.db.Exec(ctx, `UPDATE app.after_sales_replies SET state='verifying' WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5 AND conversation_id=$6 AND revision=$7 AND state='reserved' AND attempt=$8`, r.Store, owner, r.Site, r.Seller, r.Kind, conversation, revision, attempt); err == nil {
				r.checkReason = verify(ctx, resp)
				if r.checkReason == "" {
					state = "accepted"
				}
			}
		}
	}
	return s.finishReply(ctx, owner, r, conversation, revision, attempt, 0, state)
}

func (s *Service) finishReply(ctx context.Context, owner string, r AfterSalesReply, conversation, revision string, attempt int64, checks int, state string) error {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	tag, err := s.db.Exec(finish, `UPDATE app.after_sales_replies SET state=$8,check_reason=CASE WHEN $8 IN ('unknown','rejected') THEN NULLIF($11,'') END,
 last_manual_check_state=CASE WHEN $12 THEN $8 ELSE last_manual_check_state END,
 retry_at=CASE WHEN $8='unknown' AND $5<>'claim' AND checks<6 THEN now()+interval '1 minute'*(1<<checks) END
 WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5 AND conversation_id=$6 AND revision=$7 AND state IN ('reserved','verifying') AND attempt=$9 AND checks=$10 AND ($13::timestamptz IS NULL OR retry_at=$13)`, r.Store, owner, r.Site, r.Seller, r.Kind, conversation, revision, state, attempt, checks, r.checkReason, r.manualCheck, r.checkLeaseUntil)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrReplyUnknown
	}
	if state == "accepted" {
		return nil
	}
	if r.Kind == "claim" && state == "rejected" {
		return ErrClaimReplyRejected
	}
	return ErrReplyUnknown
}

// RecoverReply claims one due receipt independently of all send switches.
func (s *Service) RecoverReply(ctx context.Context) error {
	// Claim leases expire locally; never issue a claim-message GET for recovery.
	expireCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	_, err := s.db.Exec(expireCtx, `UPDATE app.after_sales_replies SET state='unknown',retry_at=NULL,check_reason='lease_expired'
 WHERE ctid IN (SELECT ctid FROM app.after_sales_replies WHERE kind='claim' AND state IN ('reserved','verifying')
 AND retry_at<=now() ORDER BY retry_at LIMIT 100 FOR UPDATE SKIP LOCKED)`)
	cancel()
	if err != nil {
		return err
	}
	return s.recoverReply(backgroundOrderRead(ctx), "", "", AfterSalesTarget{})
}

// RecheckAfterSalesReply reads the platform using current credentials only.
func (s *Service) RecheckAfterSalesReply(ctx context.Context, owner, kind string, target AfterSalesTarget, expected ...ReplyDraftEvidence) error {
	if len(expected) > 1 {
		return ErrInvalidAfterSalesFilter
	}
	if len(expected) == 1 {
		if _, ok := expected[0].decoded(kind); !ok || (kind == "question" && expected[0].Revision != target.Resource) {
			return ErrInvalidAfterSalesFilter
		}
	}
	switch kind {
	case "question":
		if !target.valid(owner, "marketplace_questions") {
			return ErrInvalidAfterSalesFilter
		}
	case "message":
		if s.cfg.AfterSalesExplicitOpenEnabled {
			return ErrAfterSalesSyncDisabled
		}
		scope := packScope{target.Site, target.Seller, target.Resource}
		if !validUUID(owner) || !validUUID(target.Store) || !scope.valid() {
			return ErrInvalidAfterSalesFilter
		}
	default:
		return ErrInvalidAfterSalesFilter
	}
	if s.db == nil {
		return ErrAfterSalesSyncDisabled
	}
	if len(expected) == 1 {
		bounded, cancel := context.WithTimeout(ctx, 14*time.Second)
		defer cancel()
		ctx = bounded
		content, _ := expected[0].decoded(kind)
		var accepted bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.after_sales_replies
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5
 AND conversation_id=$6 AND revision=$7 AND content_hash=$8 AND state='accepted')`, owner, target.Store, target.Site, target.Seller, kind, target.Resource, expected[0].Revision, content).Scan(&accepted); err != nil {
			return err
		}
		if accepted {
			return nil
		}
	}
	return s.recoverReply(ctx, owner, kind, target, expected...)
}

// Only claimed receipt recovery opts into a distinct, proven predispatch error.
type replyRecoveryReadKey struct{}

var errReplyRecoveryReadNotDispatched = errors.New("reply recovery local permit unavailable before dispatch")

const replyRecoveryReadNotDispatchedReason = "local_permit_not_dispatched"

func (s *Service) recoverReply(ctx context.Context, manualOwner, manualKind string, target AfterSalesTarget, expected ...ReplyDraftEvidence) error {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	var r AfterSalesReply
	var owner, conversation string
	var attempt int64
	var checks int
	var content []byte
	manual := manualOwner != ""
	var expectedRevision string
	var expectedContent []byte
	if manual && len(expected) == 1 {
		expectedRevision = expected[0].Revision
		expectedContent, _ = expected[0].decoded(manualKind)
	}
	r.manualCheck = manual
	query := "UPDATE app.after_sales_replies SET state='verifying',checks=checks+1,retry_at=now()+interval '1 minute'," +
		"last_manual_check_at=CASE WHEN $1 THEN now() ELSE last_manual_check_at END," +
		"manual_checks=manual_checks+CASE WHEN $1 THEN 1 ELSE 0 END," +
		"last_manual_check_state=CASE WHEN $1 THEN 'verifying' WHEN last_manual_check_state='verifying' THEN 'unknown' ELSE last_manual_check_state END" +
		" WHERE ctid=(SELECT ctid FROM app.after_sales_replies WHERE kind IN ('question','message')" +
		" AND (NOT $8 OR kind<>'message')" +
		" AND NOT EXISTS(SELECT 1 FROM app.meli_store_connections c WHERE c.id=after_sales_replies.store_id AND c.owner_user_id=after_sales_replies.owner_user_id AND (NOT c.operations_enabled OR (after_sales_replies.kind='message' AND NOT c.messages_enabled)))" +
		" AND state IN ('reserved','unknown','verifying') AND content_hash IS NOT NULL AND source_hash IS NOT NULL" +
		" AND (NOT $1 OR $9::text='' OR (revision=$9 AND content_hash=$10::bytea))" +
		" AND (NOT $1 AND retry_at<=now() OR $1 AND owner_user_id::text=$2 AND kind=$3 AND store_id::text=$4 AND site_id=$5 AND seller_id=$6 AND conversation_id=$7" +
		" AND state='unknown' AND (last_manual_check_at IS NULL OR last_manual_check_at<=now()-interval '1 minute'))" +
		" ORDER BY retry_at NULLS LAST LIMIT 1 FOR UPDATE SKIP LOCKED)" +
		" RETURNING owner_user_id::text,store_id::text,site_id,seller_id,kind,conversation_id,revision,attempt,checks,source_hash,content_hash,retry_at"
	err := s.db.QueryRow(ctx, query, manual, manualOwner, manualKind, target.Store, target.Site, target.Seller, target.Resource, s.cfg.AfterSalesExplicitOpenEnabled, expectedRevision, expectedContent).Scan(&owner, &r.Store, &r.Site, &r.Seller, &r.Kind, &conversation, &r.Resource, &attempt, &checks, &r.sourceHash, &content, &r.checkLeaseUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		if manual {
			return ErrReplyUnknown
		}
		return nil
	}
	if err != nil {
		return err
	}
	state := "unknown"
	if manual || checks <= 6 {
		if err := s.checkStoreReadPermit(withStoreOperationScope(ctx, owner, r.Store, r.Kind == "message")); err != nil {
			if errors.Is(err, ErrStoreOperationsPaused) || errors.Is(err, ErrStoreMessagesPaused) {
				return s.deferUnsentReplyCheck(ctx, owner, r, conversation, attempt, checks, err)
			}
			if !errors.Is(err, ErrStoreNotFound) {
				// A local permit lookup failure proves no GET was dispatched;
				// preserve the unknown receipt and the existing retry budget.
				return s.deferUnsentReplyCheck(ctx, owner, r, conversation, attempt, checks, ErrReplyUnknown)
			}
			r.checkReason = "read_permit_unverified"
			return s.finishReply(ctx, owner, r, conversation, r.Resource, attempt, checks, state)
		}
		row, err := s.snapshot(ctx, owner, r.Store)
		if err == nil && row.operationsPaused {
			return s.deferUnsentReplyCheck(ctx, owner, r, conversation, attempt, checks, ErrStoreOperationsPaused)
		}
		if err != nil || tokenStatusError(row.status) != nil || row.lock != nil || row.expires == nil || !row.expires.After(time.Now()) {
			r.checkReason = "credential_unverified"
			return s.finishReply(ctx, owner, r, conversation, r.Resource, attempt, checks, state)
		}
		auth, err := s.accessFromSnapshot(owner, row)
		job := notifications.Job{OwnerID: owner, StoreID: r.Store, NotificationUserID: r.Seller, ParentSellerID: auth.SellerID, Topic: "marketplace_questions", ResourceID: r.Resource}
		r.checkReason = "scope_unverified"
		if err == nil && recheckNotificationSiteSeller(ctx, s.db, job, r.Seller, r.Seller, r.Site) == nil {
			readCtx := context.WithValue(ctx, replyRecoveryReadKey{}, true)
			if r.Kind == "message" {
				job.Topic = messageTopic
				r.checkReason = s.verifiedPackReply(readCtx, job, auth, packScope{r.Site, r.Seller, conversation}, r.sourceHash, content)
				if r.checkReason == "" {
					state = "accepted"
				}
			} else {
				r.checkReason = s.verifiedQuestionReplyReadback(readCtx, auth, job, r, r.sourceHash, content)
				if r.checkReason == "" {
					state = "accepted"
				}
			}
			// Both verification paths issue at most one GET; this reason means
			// the new permit was denied before any request was admitted.
			if r.checkReason == replyRecoveryReadNotDispatchedReason {
				return s.deferUnsentReplyCheck(ctx, owner, r, conversation, attempt, checks, ErrReplyUnknown)
			}
			if r.checkReason == "store_paused" || r.checkReason == "store_messages_paused" {
				cause := ErrStoreOperationsPaused
				if r.checkReason == "store_messages_paused" {
					cause = ErrStoreMessagesPaused
				}
				return s.deferUnsentReplyCheck(ctx, owner, r, conversation, attempt, checks, cause)
			}
		}
	}
	return s.finishReply(ctx, owner, r, conversation, r.Resource, attempt, checks, state)
}

// The original POST remains unknown. Refund only the newly claimed readback
// attempt after a proven pre-GET pause or local permit failure; the fenced CAS cannot undo another check
// or a terminal receipt. Lease expiry also fences reused check counts.
// Preserve the older check_reason and manual cooldown.
func (s *Service) deferUnsentReplyCheck(ctx context.Context, owner string, r AfterSalesReply, conversation string, attempt int64, checks int, cause error) error {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	tag, err := s.db.Exec(finish, `UPDATE app.after_sales_replies SET state='unknown',checks=checks-1,
 retry_at=CASE WHEN checks-1<6 THEN now()+interval '1 minute' END,
 manual_checks=manual_checks-CASE WHEN $10 THEN 1 ELSE 0 END,
 last_manual_check_state=CASE WHEN $10 THEN 'unknown' ELSE last_manual_check_state END
 WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5 AND conversation_id=$6 AND revision=$7
 AND state='verifying' AND attempt=$8 AND checks=$9 AND checks>0 AND (NOT $10 OR manual_checks>0) AND retry_at=$11`, r.Store, owner, r.Site, r.Seller, r.Kind, conversation, r.Resource, attempt, checks, r.manualCheck, r.checkLeaseUntil)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrReplyUnknown
	}
	return cause
}

func (s *Service) verifiedQuestionReplyReadback(ctx context.Context, auth AuthorizedStore, job notifications.Job, r AfterSalesReply, source, content []byte) string {
	ctx = withStoreOperationScope(ctx, job.OwnerID, job.StoreID, false)
	var raw json.RawMessage
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/questions/"+r.Resource, &raw)
	if errors.Is(err, errReplyRecoveryReadNotDispatched) {
		return replyRecoveryReadNotDispatchedReason
	}
	if errors.Is(err, ErrStoreOperationsPaused) {
		return "store_paused"
	}
	if err != nil || status != http.StatusOK {
		return "question_unverified"
	}
	n, err := decodeCustomerNotice(raw, job, auth, time.Now())
	var result struct {
		Answer *struct {
			Text   string `json:"text"`
			Status string `json:"status"`
		} `json:"answer"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil {
		return "question_unverified"
	}
	if n.seller == r.Seller && n.site == r.Site && bytes.Equal(replyHash(n.related+"\x00"+n.body), source) && n.status == "ANSWERED" &&
		result.Answer != nil && result.Answer.Status == "ACTIVE" && bytes.Equal(replyHash(result.Answer.Text), content) {
		return ""
	}
	return "question_unverified"
}

// Bind recovery to the full set of original IDs and their visible versions.
func packFingerprint(notices []customerNotice) []byte {
	sort.Slice(notices, func(i, j int) bool { return notices[i].id < notices[j].id })
	h := sha256.New()
	for _, n := range notices {
		for _, v := range []string{n.id, n.direction, n.status, n.created.UTC().Format(time.RFC3339Nano), n.body} {
			h.Write(replyHash(v))
		}
	}
	return h.Sum(nil)
}

func (s *Service) verifiedPackReply(ctx context.Context, job notifications.Job, auth AuthorizedStore, scope packScope, source, content []byte) string {
	reader, err := s.newPackMessageReader(job, auth, scope)
	if err != nil {
		return "scope"
	}
	notices, err := reader.replyPage(ctx, packMessagePageSize)
	switch {
	case errors.Is(err, errReplyRecoveryReadNotDispatched):
		return replyRecoveryReadNotDispatchedReason
	case errors.Is(err, ErrStoreOperationsPaused):
		return "store_paused"
	case errors.Is(err, ErrStoreMessagesPaused):
		return "store_messages_paused"
	case reader.lastStatus == 429:
		return "rate_limited"
	case reader.lastStatus >= 500:
		return "upstream"
	case err != nil && reader.lastStatus == 0:
		return "transport"
	case errors.Is(err, ErrPackConversationBlocked):
		return "conversation_blocked"
	case errors.Is(err, ErrPackConversationUnverified):
		return "conversation_unverified"
	case err != nil:
		return "history_partial"
	}
	return verifyPackHistoryReceipt(notices, job.ResourceID, source, content)
}

// The last incoming ID was the unique latest message at reservation time.
// Later activity is allowed; the complete original prefix must still match.
func verifyPackHistoryReceipt(notices []customerNotice, originalID string, source, content []byte) string {
	var anchor *customerNotice
	for i := range notices {
		if notices[i].id == originalID {
			anchor = &notices[i]
			break
		}
	}
	if anchor == nil || anchor.direction != "incoming" || anchor.status != "available" {
		return "history_changed"
	}
	var original []customerNotice
	matches := 0
	for _, n := range notices {
		if !n.created.After(anchor.created) {
			if n.id != originalID && n.created.Equal(anchor.created) {
				return "history_changed"
			}
			original = append(original, n)
			continue
		}
		if n.direction != "outgoing" {
			continue
		}
		if n.status == "pending_translation" {
			return "pending_translation"
		}
		if n.status != "available" || strings.TrimSpace(n.body) == "" {
			return "history_changed"
		}
		if bytes.Equal(replyHash(n.body), content) {
			matches++
		}
	}
	if !bytes.Equal(packFingerprint(original), source) || matches > 1 {
		return "history_changed"
	}
	if matches == 1 {
		return ""
	}
	return "not_observed"
}

func verifiedClaimReceipt(status int, body io.Reader) bool {
	if status != http.StatusOK && status != http.StatusCreated {
		return false
	}
	const cap = 4096
	b, err := io.ReadAll(io.LimitReader(body, cap+1))
	if err != nil || len(b) == 0 || len(b) > cap {
		return false
	}
	if strings.TrimSpace(string(b)) == "status 201 created" {
		return true
	}
	var receipt string
	return json.Unmarshal(b, &receipt) == nil && receipt == "status 201 created"
}

// Only documented, bounded authentication or PolicyAgent refusals establish
// that the write never ran. In particular, 400 can mean a duplicate action.
func claimNoWriteRejection(status int, body io.Reader) string {
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return ""
	}
	const maxBody = 4096
	raw, err := io.ReadAll(io.LimitReader(body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		return ""
	}
	var denied struct {
		Code      json.RawMessage `json:"code"`
		Error     string          `json:"error"`
		Message   string          `json:"message"`
		Status    int             `json:"status"`
		BlockedBy string          `json:"blocked_by"`
	}
	if json.Unmarshal(raw, &denied) != nil {
		return ""
	}
	if status == http.StatusUnauthorized && string(denied.Code) == "401" &&
		denied.Error == "unauthorized_request_error" && denied.Message == "Invalid caller.id" &&
		(denied.Status == 0 || denied.Status == status) && denied.BlockedBy == "" {
		return "claim_auth_denied"
	}
	if status == http.StatusForbidden && string(denied.Code) == `"PA_UNAUTHORIZED_RESULT_FROM_POLICIES"` &&
		denied.Status == status && denied.BlockedBy == "PolicyAgent" &&
		denied.Message == "At least one policy returned UNAUTHORIZED." && denied.Error == "" {
		return "claim_policy_denied"
	}
	return ""
}
