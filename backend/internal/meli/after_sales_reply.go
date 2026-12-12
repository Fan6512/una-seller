package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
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

// A rejected question may be re-armed manually, but only for this attempt.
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
	sourceHash  []byte
	manualCheck bool
	AfterSalesTarget
	Kind         string    `json:"kind"`
	Text         string    `json:"text"`
	Confirmed    bool      `json:"confirmed"`
	Checked      time.Time `json:"checked_at"`
	RetryAttempt int64     `json:"retry_attempt,omitempty"`
}

func (s *Service) ReplyAfterSales(ctx context.Context, owner string, r AfterSalesReply) error {
	if r.RetryAttempt < 0 || (r.RetryAttempt != 0 && r.Kind != "question") || !r.Confirmed || strings.TrimSpace(r.Text) == "" || strings.ContainsRune(r.Text, 0) || strings.ContainsRune(r.Text, utf8.RuneError) || utf8.RuneCountInString(r.Text) > 2000 {
		return ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	const topic = "marketplace_questions"
	if r.Kind != "question" || !r.valid(owner, topic) || r.Checked.IsZero() {
		return ErrInvalidAfterSalesFilter
	}
	if !s.cfg.AfterSalesAnswersEnabled {
		return ErrAfterSalesSyncDisabled
	}
	var parent, related, body string
	err := s.db.QueryRow(ctx, `SELECT parent_seller_id,related_id,body FROM app.meli_customer_notifications
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND resource_id=$5 AND checked_at=$6
 AND topic='marketplace_questions' AND status='UNANSWERED' AND answer='' AND body<>''`, owner, r.Store, r.Site, r.Seller, r.Resource, r.Checked).Scan(&parent, &related, &body)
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
		func(verifyCtx context.Context, _ *http.Response) bool {
			// The POST example's id is not the question id and its receipt omits site_id.
			// Always reconcile the exact original question resource before accepting.
			// This GET is read-only and never authorizes another POST.
			return s.verifiedQuestionReplyReadback(verifyCtx, auth, job, r, r.sourceHash, replyHash(r.Text))
		})
}

// Only this method crosses the write boundary. Never replay a POST after
// transport failure, redirect, crash, or loss of the local acknowledgement.
func (s *Service) dispatchReply(ctx context.Context, owner string, r AfterSalesReply, auth AuthorizedStore, conversation, revision, path string, payload any, verify func(context.Context, *http.Response) bool) error {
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
		if r.Kind == "question" {
			var current bool
			err := tx.QueryRow(ctx, `SELECT true FROM app.meli_customer_notifications WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND resource_id=$5 AND checked_at=$6 AND topic='marketplace_questions' AND status='UNANSWERED' AND answer='' FOR UPDATE`, r.Store, owner, r.Site, r.Seller, r.Resource, r.Checked).Scan(&current)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrAfterSalesHistoryChanged
			}
			if err != nil {
				return err
			}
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
		if r.Kind == "question" {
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
	if postErr == nil {
		defer resp.Body.Close()
		if resp.StatusCode == 200 || resp.StatusCode == 201 || resp.StatusCode == 202 {
			if _, err = s.db.Exec(ctx, `UPDATE app.after_sales_replies SET state='verifying' WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5 AND conversation_id=$6 AND revision=$7 AND state='reserved' AND attempt=$8`, r.Store, owner, r.Site, r.Seller, r.Kind, conversation, revision, attempt); err == nil && verify(ctx, resp) {
				state = "accepted"
			}
		}
	}
	return s.finishReply(ctx, owner, r, conversation, revision, attempt, 0, state)
}

func (s *Service) finishReply(ctx context.Context, owner string, r AfterSalesReply, conversation, revision string, attempt int64, checks int, state string) error {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	tag, err := s.db.Exec(finish, `UPDATE app.after_sales_replies SET state=$8,
 last_manual_check_state=CASE WHEN $11 THEN $8 ELSE last_manual_check_state END,
 retry_at=CASE WHEN $8='unknown' AND $5<>'claim' AND checks<6 THEN now()+interval '1 minute'*(1<<checks) END
 WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5 AND conversation_id=$6 AND revision=$7 AND state IN ('reserved','verifying') AND attempt=$9 AND checks=$10`, r.Store, owner, r.Site, r.Seller, r.Kind, conversation, revision, state, attempt, checks, r.manualCheck)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrReplyUnknown
	}
	if state == "accepted" {
		return nil
	}
	if state == "rejected" {
		return ErrReplyRejected
	}
	return ErrReplyUnknown
}

// RecoverReply claims one due receipt independently of all send switches.
func (s *Service) RecoverReply(ctx context.Context) error {
	return s.recoverReply(backgroundOrderRead(ctx), "", "", AfterSalesTarget{})
}

// RecheckAfterSalesReply reads the platform using current credentials only.
func (s *Service) RecheckAfterSalesReply(ctx context.Context, owner, kind string, target AfterSalesTarget) error {
	if kind != "question" || !target.valid(owner, "marketplace_questions") {
		return ErrInvalidAfterSalesFilter
	}
	if s.db == nil {
		return ErrAfterSalesSyncDisabled
	}
	return s.recoverReply(ctx, owner, kind, target)
}

func (s *Service) recoverReply(ctx context.Context, manualOwner, manualKind string, target AfterSalesTarget) error {
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	var r AfterSalesReply
	var owner, conversation string
	var attempt int64
	var checks int
	var content []byte
	manual := manualOwner != ""
	r.manualCheck = manual
	query := "UPDATE app.after_sales_replies SET state='verifying',checks=checks+1,retry_at=now()+interval '1 minute'," +
		"last_manual_check_at=CASE WHEN $1 THEN now() ELSE last_manual_check_at END," +
		"manual_checks=manual_checks+CASE WHEN $1 THEN 1 ELSE 0 END," +
		"last_manual_check_state=CASE WHEN $1 THEN 'verifying' WHEN last_manual_check_state='verifying' THEN 'unknown' ELSE last_manual_check_state END" +
		" WHERE ctid=(SELECT ctid FROM app.after_sales_replies WHERE kind='question'" +
		" AND state IN ('reserved','unknown','verifying') AND content_hash IS NOT NULL AND source_hash IS NOT NULL" +
		" AND (NOT $1 AND retry_at<=now() OR $1 AND owner_user_id::text=$2 AND kind=$3 AND store_id::text=$4 AND site_id=$5 AND seller_id=$6 AND conversation_id=$7" +
		" AND state='unknown' AND (last_manual_check_at IS NULL OR last_manual_check_at<=now()-interval '1 minute'))" +
		" ORDER BY retry_at NULLS LAST LIMIT 1 FOR UPDATE SKIP LOCKED)" +
		" RETURNING owner_user_id::text,store_id::text,site_id,seller_id,kind,conversation_id,revision,attempt,checks,source_hash,content_hash"
	err := s.db.QueryRow(ctx, query, manual, manualOwner, manualKind, target.Store, target.Site, target.Seller, target.Resource).Scan(&owner, &r.Store, &r.Site, &r.Seller, &r.Kind, &conversation, &r.Resource, &attempt, &checks, &r.sourceHash, &content)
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
		row, err := s.snapshot(ctx, owner, r.Store)
		if err != nil || tokenStatusError(row.status) != nil || row.lock != nil || row.expires == nil || !row.expires.After(time.Now()) {
			return s.finishReply(ctx, owner, r, conversation, r.Resource, attempt, checks, state)
		}
		auth, err := s.accessFromSnapshot(owner, row)
		job := notifications.Job{OwnerID: owner, StoreID: r.Store, NotificationUserID: r.Seller, ParentSellerID: auth.SellerID, Topic: "marketplace_questions", ResourceID: r.Resource}
		if err == nil && recheckNotificationSiteSeller(ctx, s.db, job, r.Seller, r.Seller, r.Site) == nil && s.verifiedQuestionReplyReadback(ctx, auth, job, r, r.sourceHash, content) {
			state = "accepted"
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
