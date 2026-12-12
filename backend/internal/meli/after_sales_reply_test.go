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
				fmt.Fprint(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"ANSWERED","answer":{"text":"edited","status":"ACTIVE"},"hold":false,"deleted_from_listing":false,"date_created":"2026-11-20T00:00:00Z"}`)
			} else {
				fmt.Fprintf(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"UNANSWERED","hold":%t,"deleted_from_listing":false,"date_created":"2026-11-20T00:00:00Z"}`, hold.Load())
			}
		case r.Method == "POST" && r.URL.Path == "/marketplace/answers":
			posts.Add(1)
			var body struct {
				ID   int    `json:"question_id"`
				Text string `json:"text"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.ID != 123 || body.Text != "reply" && body.Text != "edited" || r.Header.Get("Authorization") == "" {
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
	if err := send(); !errors.Is(err, ErrReplyUnknown) {
		t.Fatal(err)
	}
	reply.Text = "edited"
	reply.RetryAttempt = 1
	if err := send(); !errors.Is(err, ErrReplyUnknown) || posts.Load() != 1 {
		t.Fatal(err, posts.Load())
	}
	page, err := c.service.ListAfterSales(ctx, c.owner, c.store, "MLB", "question", "", 10, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].ReplyState != "unknown" || page.Items[0].CanReply {
		t.Fatal("pending state", err)
	}
	// Only independent proof of rejection permits an edited confirmation.
	if _, err = c.db.Exec(ctx, "UPDATE app.after_sales_replies SET state='rejected',retry_at=now() WHERE store_id=$1", c.store); err != nil {
		t.Fatal(err)
	}
	reply.Text = " reply "
	if err := send(); !errors.Is(err, ErrReplyRejected) || posts.Load() != 1 {
		t.Fatal(err)
	}
	reply.Text = "edited"
	status.Store(201)
	if err := send(); err != nil || posts.Load() != 2 {
		t.Fatal(err)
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
	var historyMode atomic.Int32
	var pending atomic.Bool
	var laterBuyer atomic.Bool
	pending.Store(true)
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
		if historyMode.Load() != 0 {
			old := syntheticPackMessage("dddddddddddddddd", "MLB", "700", "987654", "12345")
			old["text"] = "reply"
			if historyMode.Load() == 1 {
				old["message_date"] = map[string]string{"created": "2026-12-09T00:00:00Z"}
			}
			messages = append(messages, old)
		}
		if sent.Load() {
			seller := syntheticPackMessage("cccccccccccccccc", "MLB", "700", "987654", "12345")
			seller["text"] = "reply"
			if pending.Load() {
				seller["status"] = "pending_translation"
			}
			seller["message_date"] = map[string]string{"created": "2026-12-11T00:00:00Z", "read": ""}
			messages = append(messages, seller)
			if laterBuyer.Load() {
				next := syntheticPackMessage("eeeeeeeeeeeeeeee", "MLB", "700", "12345", "987654")
				next["message_date"] = map[string]string{"created": "2026-12-12T00:00:00Z"}
				messages = append(messages, next)
			}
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
	for _, mode := range []int32{1, 2} {
		historyMode.Store(mode)
		if err := c.service.ReplyAfterSales(ctx, c.owner, reply); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 0 {
			t.Fatal(mode, err)
		}
	}
	historyMode.Store(0)
	if err := c.service.ReplyAfterSales(ctx, c.owner, reply); !errors.Is(err, ErrReplyUnknown) {
		t.Fatal(err)
	}
	var reason string
	if err = c.db.QueryRow(ctx, "UPDATE app.after_sales_replies SET retry_at=now() WHERE store_id=$1 RETURNING check_reason", c.store).Scan(&reason); err != nil || reason != "pending_translation" {
		t.Fatal(reason, err)
	}
	pending.Store(false)
	laterBuyer.Store(true)
	fresh, err := NewService(c.db, c.service.cfg)
	if err != nil {
		t.Fatal(err)
	}
	fresh.apiURL = c.service.apiURL
	fresh.cfg.AfterSalesPackRepliesEnabled = false
	fresh.cfg.AfterSalesConversationSyncEnabled = false
	if err = fresh.RecoverReply(ctx); err != nil || posts.Load() != 1 {
		t.Fatal(err, posts.Load())
	}
	var receiptState string
	if err = c.db.QueryRow(ctx, "SELECT state FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&receiptState); err != nil || receiptState != "accepted" {
		t.Fatal("new buyer message must not prevent receipt recovery", receiptState, err)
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
		{"message", http.StatusUnauthorized, `{"code":401,"error":"unauthorized_request_error"}`, true},
		{"message", http.StatusNotFound, `{"code":404,"error":"not_found_error"}`, true},
		{"message", http.StatusUnauthorized, `{"code":401,"error":"unauthorized_request_error","status":null}`, false},
		{"message", http.StatusUnauthorized, `{"code":404,"error":"unauthorized_request_error"}`, false},
		{"message", http.StatusUnauthorized, `{"code":401,"error":"unauthorized_request_error","status":404}`, false},
		{"message", http.StatusNotFound, `{"code":404,"error":"not_found_error","status":404}`, true},
		{"message", http.StatusForbidden, `{"code":"PA_UNAUTHORIZED_RESULT_FROM_POLICIES","status":403}`, false},
		{"claim", http.StatusUnauthorized, `{"code":401,"error":"unauthorized_request_error","status":401}`, true},
		{"claim", http.StatusUnauthorized, `{"code":401,"error":"unauthorized_request_error","message":"Invalid caller.id","cause":null}`, true},
		{"claim", http.StatusNotFound, `{"code":404,"error":"not_found_error","cause":null}`, true},
		{"claim", http.StatusForbidden, `{"code":403,"error":"forbidden_error","message":"Forbidden for CBT model 6 sellers.","cause":null}`, true},
		{"claim", http.StatusForbidden, `{"code":404,"error":"forbidden_error","message":"Forbidden for CBT model 6 sellers."}`, false},
		{"claim", http.StatusUnauthorized, `{"code":401,"error":"unauthorized_request_error","status":403}`, false},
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
func TestAfterSalesQuestionReplyRecoveryPostgres(t *testing.T) {
	for _, failure := range []string{"reset", "timeout", "proxy", "503", "202"} {
		t.Run(failure, func(t *testing.T) {
			var posts atomic.Int32
			var visible atomic.Bool
			c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts.Add(1)
					switch failure {
					case "reset":
						panic(http.ErrAbortHandler)
					case "timeout":
						time.Sleep(500 * time.Millisecond)
					case "proxy":
						fmt.Fprint(w, "<html>proxy</html>")
					case "503":
						w.WriteHeader(503)
					case "202":
						w.WriteHeader(202)
					}
					return
				}
				if visible.Load() {
					fmt.Fprint(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"ANSWERED","answer":{"text":"one\ntwo","status":"ACTIVE"},"date_created":"2026-11-20T00:00:00Z"}`)
					return
				}
				if posts.Load() > 0 && failure == "202" {
					w.WriteHeader(504)
					return
				}
				fmt.Fprint(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"UNANSWERED","hold":false,"deleted_from_listing":false,"date_created":"2026-11-20T00:00:00Z"}`)
			})
			ctx := t.Context()
			checked := time.Now().UTC().Truncate(time.Microsecond)
			if _, err := c.db.Exec(ctx, `INSERT INTO app.meli_customer_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,body,created_at,checked_at)
 VALUES($1,$2,$3,'987654','MLB','marketplace_questions','123','CBT123','UNANSWERED','question',now(),$4)`, c.store, c.owner, c.parent, checked); err != nil {
				t.Fatal(err)
			}
			c.service.cfg.AfterSalesAnswersEnabled = true
			if failure == "timeout" {
				c.service.client = &http.Client{Timeout: 250 * time.Millisecond}
			}
			reply := AfterSalesReply{AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", "123"}, Kind: "question", Text: " one\r\ntwo ", Confirmed: true, Checked: checked}
			clients := 2
			if failure == "202" {
				clients = 1
			}
			results := make(chan error, clients)
			for range clients {
				go func() { results <- c.service.ReplyAfterSales(ctx, c.owner, reply) }()
			}
			for range clients {
				err := <-results
				if !errors.Is(err, ErrReplyUnknown) && !errors.Is(err, ErrOrderBusy) && !errors.Is(err, ErrAfterSalesHistoryChanged) {
					t.Fatal(err)
				}
			}
			var state string
			if err := c.db.QueryRow(ctx, "SELECT state FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&state); err != nil || state != "unknown" || posts.Load() != 1 {
				t.Fatal(state, err, posts.Load())
			}
			if failure == "reset" {
				state = "reserved"
			}
			if _, err := c.db.Exec(ctx, "UPDATE app.after_sales_replies SET state=$2,retry_at=now() WHERE store_id=$1", c.store, state); err != nil {
				t.Fatal(err)
			}
			fresh, err := NewService(c.db, c.service.cfg)
			if err != nil {
				t.Fatal(err)
			}
			fresh.apiURL = c.service.apiURL
			fresh.cfg.AfterSalesAnswersEnabled = false
			visible.Store(true)
			if failure == "202" {
				if _, err = c.db.Exec(ctx, "UPDATE app.after_sales_replies SET state='unknown',checks=6,retry_at=NULL WHERE store_id=$1", c.store); err != nil {
					t.Fatal(err)
				}
				if err = fresh.RecheckAfterSalesReply(ctx, "00000000-0000-4000-8000-000000000001", "question", reply.AfterSalesTarget); !errors.Is(err, ErrReplyUnknown) {
					t.Fatal("foreign owner", err)
				}
				if err = fresh.RecheckAfterSalesReply(ctx, c.owner, "question", reply.AfterSalesTarget); err != nil {
					t.Fatal("manual recovery after exhaustion", err)
				}
				var attempt, count int
				var last string
				if err = c.db.QueryRow(ctx, "SELECT attempt,manual_checks,last_manual_check_state FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&attempt, &count, &last); err != nil || attempt != 1 || count != 1 || last != "accepted" {
					t.Fatal(attempt, count, last, err)
				}
			} else if err = fresh.RecoverReply(ctx); err != nil {
				t.Fatal(err)
			}
			if err = c.db.QueryRow(ctx, "SELECT state FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&state); err != nil || state != "accepted" || posts.Load() != 1 {
				t.Fatal(state, err, posts.Load())
			}
		})
	}
}

func TestPackReceiptAllowsLaterActivity(t *testing.T) {
	at := time.Now().UTC()
	buyer := customerNotice{id: "buyer", direction: "incoming", status: "available", body: "question", created: at}
	reply := customerNotice{id: "reply", direction: "outgoing", status: "available", body: "answer", created: at.Add(time.Second)}
	next := customerNotice{id: "next", direction: "incoming", status: "available", body: "next question", created: at.Add(2 * time.Second)}
	source := packFingerprint([]customerNotice{buyer})
	content := replyHash("answer")
	if got := verifyPackHistoryReceipt([]customerNotice{next, buyer, reply}, buyer.id, source, content); got != "" {
		t.Fatal(got)
	}
	duplicate := reply
	duplicate.id = "duplicate"
	duplicate.created = at.Add(3 * time.Second)
	if got := verifyPackHistoryReceipt([]customerNotice{buyer, reply, next, duplicate}, buyer.id, source, content); got != "history_changed" {
		t.Fatal(got)
	}
	changed := buyer
	changed.body = "different"
	if got := verifyPackHistoryReceipt([]customerNotice{changed, reply}, buyer.id, source, content); got != "history_changed" {
		t.Fatal(got)
	}
}
