package meli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAfterSalesQuestionReplyPostgres(t *testing.T) {
	var posts atomic.Int32
	var hold atomic.Bool
	var answered atomic.Bool
	var status atomic.Int32
	status.Store(429)
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/marketplace/questions/123":
			if answered.Load() {
				fmt.Fprint(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"ANSWERED","answer":{"text":"reply","status":"ACTIVE"},"hold":false,"deleted_from_listing":false,"date_created":"2026-11-20T00:00:00Z"}`)
			} else {
				fmt.Fprintf(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"UNANSWERED","hold":%t,"deleted_from_listing":false,"date_created":"2026-11-20T00:00:00Z"}`, hold.Load())
			}
		case r.Method == "POST" && r.URL.Path == "/marketplace/answers":
			posts.Add(1)
			var body struct {
				ID   int    `json:"question_id"`
				Text string `json:"text"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.ID != 123 || body.Text != "reply" || r.Header.Get("Authorization") == "" {
				t.Error("bad answer payload")
			}
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(int(status.Load()))
			if status.Load() == 201 {
				answered.Store(true)
				fmt.Fprint(w, `{"id":6894368802,"seller_id":987654,"text":"question","item_id":"CBT123","status":"ANSWERED","answer":{"text":"reply","status":"ACTIVE"}}`)
			}
		default:
			t.Error("unexpected request")
			http.NotFound(w, r)
		}
	})
	ctx := t.Context()
	checked := time.Now().UTC().Truncate(time.Microsecond)
	reply := AfterSalesReply{AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", "123"}, Kind: "question", Text: "reply", Confirmed: true, Checked: checked}
	send := func() error { return c.service.ReplyAfterSales(ctx, c.owner, reply) }
	if err := send(); !errors.Is(err, ErrAfterSalesSyncDisabled) {
		t.Fatal(err)
	}
	c.service.cfg.AfterSalesAnswersEnabled = true
	reply.Confirmed = false
	if err := send(); !errors.Is(err, ErrInvalidAfterSalesFilter) {
		t.Fatal(err)
	}
	reply.Confirmed = true
	if err := send(); !errors.Is(err, ErrSiteNotAuthorized) || len(c.calls()) != 0 {
		t.Fatal(err)
	}
	_, err := c.db.Exec(ctx, `INSERT INTO app.meli_customer_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,body,created_at,checked_at)
 VALUES($1,$2,$3,'987654','MLB','marketplace_questions','123','CBT123','UNANSWERED','question',now(),$4)`, c.store, c.owner, c.parent, checked)
	if err != nil {
		t.Fatal(err)
	}
	hold.Store(true)
	if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) {
		t.Fatal(err)
	}
	hold.Store(false)
	var rejection *ReplyRejection
	if err := send(); !errors.As(err, &rejection) || rejection.Attempt != 1 || time.Until(rejection.RetryAt) < 110*time.Second {
		t.Fatal("first rejection", err)
	}
	if err := send(); !errors.As(err, &rejection) || posts.Load() != 1 {
		t.Fatal("normal confirmation must not replay", err, posts.Load())
	}
	reply.RetryAttempt = rejection.Attempt
	if err := send(); !errors.As(err, &rejection) || posts.Load() != 1 {
		t.Fatal("retry before cooldown", err, posts.Load())
	}
	expire := func() {
		t.Helper()
		if _, err := c.db.Exec(ctx, "UPDATE app.after_sales_replies SET retry_at=now()-interval '1 second' WHERE store_id=$1", c.store); err != nil {
			t.Fatal(err)
		}
	}
	expire()
	if err := send(); !errors.As(err, &rejection) || rejection.Attempt != 2 || posts.Load() != 2 {
		t.Fatal("second confirmed rejection", err, posts.Load())
	}
	expire()
	if err := send(); !errors.As(err, &rejection) || posts.Load() != 2 {
		t.Fatal("old confirmation replayed", err, posts.Load())
	}
	reply.RetryAttempt = rejection.Attempt
	status.Store(201)
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 3 {
		t.Fatal("repeat", err, posts.Load())
	}
}

func TestAfterSalesPackReplyPostgres(t *testing.T) {
	var posts atomic.Int32
	var active atomic.Bool
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			var body map[string]string
			if r.URL.Path != "/marketplace/messages/packs/700" || json.NewDecoder(r.Body).Decode(&body) != nil || body["text"] != "reply" || len(body) != 1 {
				t.Error("wrong pack payload")
			}
			w.WriteHeader(502)
			return
		}
		if !assertReadOnlyPackRequest(t, w, r, "700") {
			return
		}
		state := "blocked"
		if active.Load() {
			state = "active"
		}
		json.NewEncoder(w).Encode(map[string]any{"paging": map[string]int{"offset": 0, "limit": 30, "total": 1}, "conversation_status": map[string]string{"status": state, "path": "/packs/700/seller/987654"}, "messages": []any{syntheticPackMessage(newPackMessageID, "MLB", "700", "12345", "987654")}})
	})
	seedMessageOrder(t, c, "MLB", "700")
	ctx := t.Context()
	c.service.cfg.AfterSalesConversationSyncEnabled = true
	if _, err := c.service.RefreshAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", ""); err != nil {
		t.Fatal(err)
	}
	page, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || len(page.Items) != 1 {
		t.Fatal(err)
	}
	reply := AfterSalesReply{AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", newPackMessageID}, Kind: "message", Text: "reply", Confirmed: true, Checked: page.Items[0].CheckedAt}
	send := func() error { return c.service.ReplyAfterSales(ctx, c.owner, reply) }
	if err := send(); !errors.Is(err, ErrAfterSalesSyncDisabled) {
		t.Fatal(err)
	}
	c.service.cfg.AfterSalesPackRepliesEnabled = true
	if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) {
		t.Fatal(err)
	}
	active.Store(true)
	refresh, err := c.service.RefreshAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", "")
	if err != nil || !refresh.ReplyPreflightEligible {
		t.Fatal("complete bounded pack was not eligible", err)
	}
	page, err = c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || len(page.Items) != 1 {
		t.Fatal(err)
	}
	reply.Checked = page.Items[0].CheckedAt
	for range 2 {
		if err := send(); !errors.Is(err, ErrReplyUnknown) {
			t.Fatal(err)
		}
	}
	if posts.Load() != 1 {
		t.Fatal("ambiguous reply replayed", posts.Load())
	}
}

func TestAfterSalesPackReplyRequiresReadbackPostgres(t *testing.T) {
	var posts atomic.Int32
	var sent atomic.Bool
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
			var body map[string]string
			if r.URL.Path != "/marketplace/messages/packs/700" || json.NewDecoder(r.Body).Decode(&body) != nil || body["text"] != "reply" || len(body) != 1 {
				t.Error("wrong pack payload")
			}
			sent.Store(true)
			w.WriteHeader(http.StatusCreated)
			return
		}
		if !assertReadOnlyPackRequest(t, w, r, "700") {
			return
		}
		buyer := syntheticPackMessage(newPackMessageID, "MLB", "700", "12345", "987654")
		messages := []map[string]any{buyer}
		if sent.Load() {
			seller := syntheticPackMessage("cccccccccccccccc", "MLB", "700", "987654", "12345")
			seller["text"] = "reply"
			seller["message_date"] = map[string]string{"created": "2026-12-11T00:00:00Z", "read": ""}
			messages = append(messages, seller)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"paging":              map[string]int{"offset": 0, "limit": 30, "total": len(messages)},
			"conversation_status": map[string]string{"status": "active", "path": "/packs/700/seller/987654"},
			"messages":            messages,
		})
	})
	seedMessageOrder(t, c, "MLB", "700")
	ctx := t.Context()
	c.service.cfg.AfterSalesConversationSyncEnabled = true
	c.service.cfg.AfterSalesPackRepliesEnabled = true
	if _, err := c.service.RefreshAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", ""); err != nil {
		t.Fatal(err)
	}
	page, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || len(page.Items) != 1 {
		t.Fatal(err)
	}
	reply := AfterSalesReply{
		AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", newPackMessageID},
		Kind:             "message", Text: "reply", Confirmed: true, Checked: page.Items[0].CheckedAt,
	}
	if err := c.service.ReplyAfterSales(ctx, c.owner, reply); err != nil {
		t.Fatal("readback did not confirm the newly created outgoing message:", err)
	}
	if err := c.service.ReplyAfterSales(ctx, c.owner, reply); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 1 {
		t.Fatal("stale buyer turn was not protected from replay:", err, posts.Load())
	}
}

func TestAfterSalesQuestionReply202RequiresQuestionReadbackPostgres(t *testing.T) {
	var posts atomic.Int32
	var answered atomic.Bool
	var readbacks atomic.Int32
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/marketplace/questions/123":
			if answered.Load() {
				readbacks.Add(1)
				fmt.Fprint(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"ANSWERED","answer":{"text":"reply","status":"ACTIVE"},"hold":false,"deleted_from_listing":false,"date_created":"2026-11-20T00:00:00Z"}`)
			} else {
				fmt.Fprint(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"UNANSWERED","hold":false,"deleted_from_listing":false,"date_created":"2026-11-20T00:00:00Z"}`)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/marketplace/answers":
			posts.Add(1)
			var body struct {
				ID   int    `json:"question_id"`
				Text string `json:"text"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.ID != 123 || body.Text != "reply" {
				t.Error("bad answer payload")
			}
			answered.Store(true)
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	ctx := t.Context()
	checked := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := c.db.Exec(ctx, `INSERT INTO app.meli_customer_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,body,created_at,checked_at)
 VALUES($1,$2,$3,'987654','MLB','marketplace_questions','123','CBT123','UNANSWERED','question',now(),$4)`, c.store, c.owner, c.parent, checked); err != nil {
		t.Fatal(err)
	}
	c.service.cfg.AfterSalesAnswersEnabled = true
	reply := AfterSalesReply{
		AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", "123"},
		Kind:             "question", Text: "reply", Confirmed: true, Checked: checked,
	}
	if err := c.service.ReplyAfterSales(ctx, c.owner, reply); err != nil {
		t.Fatal("202 was not reconciled through the question resource:", err)
	}
	if posts.Load() != 1 || readbacks.Load() != 1 {
		t.Fatalf("unexpected POST/readback counts: posts=%d readbacks=%d", posts.Load(), readbacks.Load())
	}
	if err := c.service.ReplyAfterSales(ctx, c.owner, reply); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 1 {
		t.Fatalf("a confirmed answer was replayed: err=%v posts=%d", err, posts.Load())
	}
}

func TestReplyNoWriteErrorRequiresExplicitDocumentedBody(t *testing.T) {
	cases := []struct {
		kind   string
		status int
		body   string
		want   bool
	}{
		{"message", http.StatusUnauthorized, `{"code":401,"error":"unauthorized_request_error","status":401}`, true},
		{"message", http.StatusNotFound, `{"code":404,"error":"not_found_error","status":404}`, true},
		{"message", http.StatusForbidden, `{"code":"PA_UNAUTHORIZED_RESULT_FROM_POLICIES","status":403}`, false},
		{"claim", http.StatusUnauthorized, `{"code":401,"error":"unauthorized_request_error","status":401}`, true},
		{"claim", http.StatusForbidden, `{"code":"PA_UNAUTHORIZED_RESULT_FROM_POLICIES","status":403}`, true},
		{"claim", http.StatusForbidden, `{"code":403,"error":"forbidden_error","message":"Forbidden for CBT model 6 sellers.","status":403}`, true},
		{"claim", http.StatusForbidden, `{"code":403,"error":"forbidden_error","message":"seller has already responded","status":403}`, false},
		{"claim", http.StatusNotFound, `{"code":404,"error":"not_found_error","status":404}`, true},
		{"claim", http.StatusBadRequest, `{"error":"bad_request","message":"duplicate action already performed","status":400}`, false},
		{"claim", http.StatusConflict, `{"error":"conflict","status":409}`, false},
		{"claim", http.StatusTooManyRequests, `{"error":"rate_limited","status":429}`, false},
	}
	for _, tc := range cases {
		if got := verifiedNoWriteReplyError(tc.kind, tc.status, strings.NewReader(tc.body)); got != tc.want {
			t.Fatalf("kind=%s status=%d body=%s got=%t want=%t", tc.kind, tc.status, tc.body, got, tc.want)
		}
	}
}
