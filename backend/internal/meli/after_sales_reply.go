package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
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

type AfterSalesReply struct {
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
	if r.RetryAttempt < 0 || (r.RetryAttempt != 0 && r.Kind != "question") || !r.Confirmed || strings.TrimSpace(r.Text) == "" || strings.ContainsRune(r.Text, 0) || strings.ContainsRune(r.Text, utf8.RuneError) || utf8.RuneCountInString(r.Text) > 2000 {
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
		return s.dispatchReply(ctx, owner, r, auth, r.Resource, thread.turn, "/marketplace/v2/claims/"+r.Resource+"/actions/send-message", map[string]string{"receiver_role": thread.Receiver, "message": r.Text},
			func(_ context.Context, resp *http.Response) bool {
				// Claim messages document a 201 response with this literal receipt.
				// Do not issue another GET here: claim-message reads may affect read state.
				return verifiedClaimReceipt(resp.StatusCode, resp.Body)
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
		beforeIDs := make(map[string]struct{}, len(notices))
		for _, notice := range notices {
			beforeIDs[notice.id] = struct{}{}
		}
		return s.dispatchReply(ctx, owner, r, auth, related, r.Resource, "/marketplace/messages/packs/"+related, map[string]string{"text": r.Text},
			func(verifyCtx context.Context, _ *http.Response) bool {
				return s.verifiedPackReply(verifyCtx, job, auth, scope, beforeIDs, r.Text)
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
	return s.dispatchReply(ctx, owner, r, auth, r.Resource, r.Resource, "/marketplace/answers", map[string]any{"question_id": json.Number(r.Resource), "text": r.Text},
		func(verifyCtx context.Context, _ *http.Response) bool {
			// The POST example's id is not the question id and its receipt omits site_id.
			// Always reconcile the exact original question resource before accepting.
			return s.verifiedQuestionReplyReadback(verifyCtx, auth, job, r, related, body)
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
		args := []any{r.Store, owner, r.Site, r.Seller, r.Kind, conversation, revision, auth.accessCipher}
		var err error
		if r.RetryAttempt == 0 {
			err = tx.QueryRow(ctx, `INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision)
 SELECT id,owner_user_id,$3,$4,$5,$6,$7 FROM app.meli_store_connections
 WHERE id=$1 AND owner_user_id=$2 AND access_token_ciphertext=$8 AND access_token_expires_at>now()
 ON CONFLICT DO NOTHING RETURNING attempt`, args...).Scan(&attempt)
		} else {
			err = tx.QueryRow(ctx, `UPDATE app.after_sales_replies a SET state='unknown', attempt=a.attempt+1, retry_at=NULL
 FROM app.meli_store_connections s
 WHERE a.store_id=$1 AND a.owner_user_id=$2 AND a.site_id=$3 AND a.seller_id=$4 AND a.kind=$5
 AND a.conversation_id=$6 AND a.revision=$7 AND a.state='rejected' AND a.retry_at<=clock_timestamp() AND a.attempt=$9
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
	resp, err := client.Do(req)
	if err != nil {
		return ErrReplyUnknown
	}
	defer resp.Body.Close()
	state := "accepted"
	var retryAt *time.Time
	switch resp.StatusCode {
	case 200, 201, 202:
		if verify == nil || !verify(ctx, resp) {
			return ErrReplyUnknown
		}
	case 400, 401, 403, 404, 409, 422, 429:
		if r.Kind == "question" {
			state = "rejected"
			t := questionRetryAt(time.Now().UTC(), resp.Header.Get("Retry-After"))
			retryAt = &t
		} else if verifiedNoWriteReplyError(r.Kind, resp.StatusCode, resp.Body) {
			state = "rejected"
		} else {
			// A status alone cannot distinguish a hard rejection from a write
			// that already happened (for example duplicate-action 400 or 403).
			return ErrReplyUnknown
		}
	default:
		return ErrReplyUnknown
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	tag, err := s.db.Exec(finish, `UPDATE app.after_sales_replies SET state=$8,retry_at=$10 WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND seller_id=$4 AND kind=$5 AND conversation_id=$6 AND revision=$7 AND state='unknown' AND attempt=$9`, r.Store, owner, r.Site, r.Seller, r.Kind, conversation, revision, state, attempt, retryAt)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrReplyUnknown
	}
	if state == "rejected" {
		if retryAt != nil {
			return &ReplyRejection{Attempt: attempt, RetryAt: *retryAt}
		}
		return ErrReplyRejected
	}
	return nil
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
	if json.Unmarshal(b, &response) != nil || (response.Status != 0 && response.Status != status) {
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

func (s *Service) verifiedQuestionReplyReadback(ctx context.Context, auth AuthorizedStore, job notifications.Job, r AfterSalesReply, related, questionText string) bool {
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
	return n.seller == r.Seller && n.site == r.Site && n.related == related &&
		n.body == questionText && n.status == "ANSWERED" &&
		result.Answer != nil && result.Answer.Status == "ACTIVE" && result.Answer.Text == r.Text
}

func (s *Service) verifiedPackReply(ctx context.Context, job notifications.Job, auth AuthorizedStore, scope packScope, beforeIDs map[string]struct{}, text string) bool {
	reader, err := s.newPackMessageReader(job, auth, scope)
	if err != nil {
		return false
	}
	reader.requireActive = true
	notices, cursor, err := reader.history(ctx, packHistoryCursor{})
	if err != nil || cursor.next < cursor.stop {
		return false
	}
	for _, notice := range notices {
		if _, existed := beforeIDs[notice.id]; existed {
			continue
		}
		if notice.site == scope.site && notice.seller == scope.seller && notice.related == scope.pack &&
			notice.direction == "outgoing" && notice.status == "available" && notice.body == text {
			return true
		}
	}
	return false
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
	if strings.EqualFold(strings.TrimSpace(string(b)), "status 201 created") {
		return true
	}
	var receipt string
	return json.Unmarshal(b, &receipt) == nil && strings.EqualFold(receipt, "status 201 created")
}

func questionRetryAt(now time.Time, value string) time.Time {
	at := now.Add(time.Minute)
	if t, err := http.ParseTime(value); err == nil && t.After(at) {
		return t
	}
	if sec, err := strconv.ParseInt(value, 10, 64); err == nil && sec > 60 {
		const maxSeconds = int64((1<<63 - 1) / int64(time.Second))
		return now.Add(time.Duration(min(sec, maxSeconds)) * time.Second)
	}
	return at
}
