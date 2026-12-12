package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	ErrReplyUnknown  = errors.New("after-sales reply outcome unknown or already reserved")
	ErrReplyRejected = errors.New("after-sales reply rejected")
)

// A rejected reply may be re-armed manually, but only for this attempt.
type ReplyRejection struct {
	Attempt int64
	RetryAt time.Time
}

func (*ReplyRejection) Error() string { return ErrReplyRejected.Error() }
func (*ReplyRejection) Unwrap() error { return ErrReplyRejected }

func replyHash(text string) []byte {
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))))
	return sum[:]
}

type AfterSalesReply struct {
	checkReason string
	sourceHash  []byte
	AfterSalesTarget
	Revision     string    `json:"revision"`
	Receiver     string    `json:"receiver_role"`
	Kind         string    `json:"kind"`
	Text         string    `json:"text"`
	Confirmed    bool      `json:"confirmed"`
	Checked      time.Time `json:"checked_at"`
	RetryAttempt int64     `json:"retry_attempt,omitempty"`
}

func (s *Service) ReplyAfterSales(ctx context.Context, owner string, r AfterSalesReply) error {
	if r.RetryAttempt < 0 || !r.Confirmed || strings.TrimSpace(r.Text) == "" || strings.ContainsRune(r.Text, 0) || strings.ContainsRune(r.Text, utf8.RuneError) || utf8.RuneCountInString(r.Text) > 2000 {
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
		topic, enabled = messageTopic, s.cfg.AfterSalesPackRepliesEnabled && s.cfg.AfterSalesConversationSyncEnabled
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
		reader.requireActive = true
		notices, cursor, err := reader.history(ctx, packHistoryCursor{})
		if err != nil {
			return err
		}
		// No ordering guarantee. Never infer the last buyer turn from a partial pack.
		if cursor.next < cursor.stop || len(notices) == 0 {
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
			if n.status == "pending_translation" || n.direction == "outgoing" && bytes.Equal(replyHash(n.body), replyHash(r.Text)) {
				return ErrAfterSalesHistoryChanged
			}
		}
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
			if s.verifiedQuestionReplyReadback(verifyCtx, auth, job, r, r.sourceHash, replyHash(r.Text)) {
				return ""
			}
			return "question_unverified"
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
		var err error
		if r.RetryAttempt == 0 {
			err = tx.QueryRow(ctx, `INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state,content_hash,source_hash,retry_at)
 SELECT id,owner_user_id,$3,$4,$5,$6,$7,'reserved',$9,$10,now()+interval '1 minute' FROM app.meli_store_connections
 WHERE id=$1 AND owner_user_id=$2 AND access_token_ciphertext=$8 AND access_token_expires_at>now()
 ON CONFLICT DO NOTHING RETURNING attempt`, args...).Scan(&attempt)
		} else {
			err = tx.QueryRow(ctx, `UPDATE app.after_sales_replies a SET state='reserved', attempt=a.attempt+1, checks=0,content_hash=$9,source_hash=$10,retry_at=now()+interval '1 minute'
 FROM app.meli_store_connections s
 WHERE a.store_id=$1 AND a.owner_user_id=$2 AND a.site_id=$3 AND a.seller_id=$4 AND a.kind=$5
 AND a.conversation_id=$6 AND a.revision=$7 AND a.state='rejected' AND a.retry_at<=clock_timestamp() AND a.attempt=$11 AND a.content_hash<>$9
 AND s.id=a.store_id AND s.owner_user_id=a.owner_user_id AND s.access_token_ciphertext=$8 AND s.access_token_expires_at>now()
 RETURNING a.attempt`, append(args, r.RetryAttempt)...).Scan(&attempt)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		{
			var rejected ReplyRejection
			err := tx.QueryRow(ctx, `SELECT attempt,retry_at FROM app.after_sales_replies
 WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5
 AND conversation_id=$6 AND revision=$7 AND state='rejected' AND retry_at IS NOT NULL`, args[:7]...).Scan(&rejected.Attempt, &rejected.RetryAt)
			if err == nil {
				return &rejected
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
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
		if resp.StatusCode == 200 || resp.StatusCode == 201 || resp.StatusCode == 202 {
			if _, err = s.db.Exec(ctx, `UPDATE app.after_sales_replies SET state='verifying' WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5 AND conversation_id=$6 AND revision=$7 AND state='reserved' AND attempt=$8`, r.Store, owner, r.Site, r.Seller, r.Kind, conversation, revision, attempt); err == nil {
				r.checkReason = verify(ctx, resp)
				if r.checkReason == "" {
					state = "accepted"
				}
			}
		} else if (resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404) && verifiedNoWriteReplyError(r.Kind, resp.StatusCode, resp.Body) {
			state = "rejected"
		}
	}
	return s.finishReply(ctx, owner, r, conversation, revision, attempt, 0, state)
}

func (s *Service) finishReply(ctx context.Context, owner string, r AfterSalesReply, conversation, revision string, attempt int64, checks int, state string) error {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	tag, err := s.db.Exec(finish, `UPDATE app.after_sales_replies SET state=$8,check_reason=CASE WHEN $8='unknown' THEN NULLIF($11,'') END,
 retry_at=CASE WHEN $8='rejected' THEN now() WHEN $8='unknown' AND $5<>'claim' AND checks<6 THEN now()+interval '1 minute'*(1<<checks) END
 WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5 AND conversation_id=$6 AND revision=$7 AND state IN ('reserved','verifying') AND attempt=$9 AND checks=$10`, r.Store, owner, r.Site, r.Seller, r.Kind, conversation, revision, state, attempt, checks, r.checkReason)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrReplyUnknown
	}
	if state == "accepted" {
		return nil
	}
	if state == "rejected" {
		return &ReplyRejection{Attempt: attempt, RetryAt: time.Now().UTC()}
	}
	return ErrReplyUnknown
}

func verifiedNoWriteReplyError(kind string, status int, body io.Reader) bool {
	const cap = 16 * 1024
	b, err := io.ReadAll(io.LimitReader(body, cap+1))
	if err != nil || len(b) == 0 || len(b) > cap {
		return false
	}
	var response struct {
		Code    json.RawMessage `json:"code"`
		Error   string          `json:"error"`
		Message string          `json:"message"`
		Status  int             `json:"status"`
	}
	if json.Unmarshal(b, &response) != nil || response.Status != status {
		return false
	}
	code := strings.Trim(strings.TrimSpace(string(response.Code)), `"`)
	switch kind {
	case "message":
		return status == http.StatusUnauthorized && response.Error == "unauthorized_request_error" ||
			status == http.StatusNotFound && response.Error == "not_found_error"
	case "claim":
		return status == http.StatusUnauthorized && response.Error == "unauthorized_request_error" ||
			status == http.StatusForbidden && code == "PA_UNAUTHORIZED_RESULT_FROM_POLICIES" ||
			status == http.StatusForbidden && response.Error == "forbidden_error" &&
				strings.Contains(strings.ToLower(response.Message), "forbidden for cbt model 6 sellers") ||
			status == http.StatusNotFound && response.Error == "not_found_error"
	default:
		return false
	}
}

// Recover one due receipt on the existing notification maintenance tick.
// The lease survives process loss. No path from here dispatches a reply.
func (s *Service) RecoverReply(ctx context.Context) error {
	if s.cfg.AfterSalesClaimRepliesEnabled {
		// Expired claim leases become manual-only. Never read a claim for recovery.
		if _, err := s.db.Exec(ctx, `UPDATE app.after_sales_replies SET state='unknown',retry_at=NULL WHERE kind='claim' AND state IN ('reserved','verifying') AND retry_at<=now()`); err != nil {
			return err
		}
	}
	packs := s.cfg.AfterSalesPackRepliesEnabled && s.cfg.AfterSalesConversationSyncEnabled
	if !s.cfg.AfterSalesAnswersEnabled && !packs {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	var r AfterSalesReply
	var owner, conversation string
	var attempt int64
	var checks int
	var content []byte
	err := s.db.QueryRow(ctx, `UPDATE app.after_sales_replies SET state='verifying',checks=checks+1,retry_at=now()+interval '1 minute'
 WHERE ctid=(SELECT ctid FROM app.after_sales_replies WHERE retry_at<=now() AND ((kind='question' AND $1) OR (kind='message' AND $2))
 AND state IN ('reserved','unknown','verifying') AND content_hash IS NOT NULL
 ORDER BY retry_at LIMIT 1 FOR UPDATE SKIP LOCKED)
 RETURNING owner_user_id::text,store_id::text,site_id,seller_id,kind,conversation_id,revision,attempt,checks,source_hash,content_hash`, s.cfg.AfterSalesAnswersEnabled, packs).Scan(&owner, &r.Store, &r.Site, &r.Seller, &r.Kind, &conversation, &r.Resource, &attempt, &checks, &r.sourceHash, &content)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	state := "unknown"
	if checks <= 6 {
		row, err := s.snapshot(ctx, owner, r.Store)
		if err != nil || tokenStatusError(row.status) != nil || row.expires == nil || !row.expires.After(time.Now()) {
			return s.finishReply(ctx, owner, r, conversation, r.Resource, attempt, checks, state)
		}
		auth, err := s.accessFromSnapshot(owner, row)
		job := notifications.Job{OwnerID: owner, StoreID: r.Store, NotificationUserID: r.Seller, ParentSellerID: auth.SellerID, Topic: "marketplace_questions", ResourceID: r.Resource}
		if err == nil && recheckNotificationSiteSeller(ctx, s.db, job, r.Seller, r.Seller, r.Site) == nil {
			if r.Kind == "message" {
				job.Topic = messageTopic
				r.checkReason = s.verifiedPackReply(ctx, job, auth, packScope{r.Site, r.Seller, conversation}, r.sourceHash, content)
				if r.checkReason == "" {
					state = "accepted"
				}
			} else if s.verifiedQuestionReplyReadback(ctx, auth, job, r, r.sourceHash, content) {
				state = "accepted"
			}
		}
	}
	return s.finishReply(ctx, owner, r, conversation, r.Resource, attempt, checks, state)
}

func (s *Service) verifiedQuestionReplyReadback(ctx context.Context, auth AuthorizedStore, job notifications.Job, r AfterSalesReply, source, content []byte) bool {
	var raw json.RawMessage
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/questions/"+r.Resource, &raw)
	if err != nil || status != http.StatusOK {
		return false
	}
	n, err := decodeCustomerNotice(raw, job, auth, time.Now())
	var result struct {
		Answer *struct {
			Text   string `json:"text"`
			Status string `json:"status"`
		} `json:"answer"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil {
		return false
	}
	return n.seller == r.Seller && n.site == r.Site && bytes.Equal(replyHash(n.related+"\x00"+n.body), source) && n.status == "ANSWERED" &&
		result.Answer != nil && result.Answer.Status == "ACTIVE" && bytes.Equal(replyHash(result.Answer.Text), content)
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
	reader.requireActive = true
	notices, cursor, err := reader.history(ctx, packHistoryCursor{})
	switch {
	case reader.lastStatus == 429:
		return "rate_limited"
	case reader.lastStatus >= 500:
		return "upstream"
	case err != nil && reader.lastStatus == 0:
		return "transport"
	case err != nil || cursor.next < cursor.stop:
		return "history_partial"
	}
	for i, n := range notices {
		if n.status == "pending_translation" {
			return "pending_translation"
		}
		if n.direction != "outgoing" || n.status != "available" || !bytes.Equal(replyHash(n.body), content) {
			continue
		}
		for j, old := range notices {
			if i != j && !old.created.Before(n.created) {
				return "history_changed"
			}
		}
		if !bytes.Equal(packFingerprint(append(notices[:i], notices[i+1:]...)), source) {
			return "history_changed"
		}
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
