package meli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestAfterSalesQuestionReplyPostgres(t *testing.T) {
	var posts atomic.Int32
	var hold atomic.Bool
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/marketplace/questions/123":
			fmt.Fprintf(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"UNANSWERED","hold":%t,"deleted_from_listing":false,"date_created":"2026-11-20T00:00:00Z"}`, hold.Load())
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
			w.WriteHeader(http.StatusTooManyRequests)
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
	if err := send(); !errors.Is(err, ErrReplyUnknown) || posts.Load() != 1 {
		t.Fatal(err, posts.Load())
	}
	page, err := c.service.ListAfterSales(ctx, c.owner, c.store, "MLB", "question", "", 10, "")
	if err != nil || len(page.Items) != 1 || page.Items[0].ReplyState != "unknown" || page.Items[0].CanReply {
		t.Fatal("pending state", err)
	}

}

func TestAfterSalesPackReplyPostgres(t *testing.T) {
	var posts atomic.Int32
	var active atomic.Bool
	var nextBuyer, sellerOnly atomic.Bool
	const nextBuyerID, sellerCenterID, sellerOnlyID = "eeeeeeeeeeeeeeee", "ffffffffffffffff", "abababababababab"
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
		if r.URL.Path == "/marketplace/messages/unread" {
			if !nextBuyer.Load() || r.Method != http.MethodGet || r.URL.Query().Get("user_id") != "987654" ||
				r.URL.Query().Get("role") != "seller" || r.URL.Query().Get("tag") != "post_sale" {
				t.Error("unexpected unread inventory request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"userId":987654,"results":[{"resource":"/packs/700"}]}`))
			return
		}
		if !assertReadOnlyPackRequest(t, w, r, "700") {
			return
		}
		state := "blocked"
		if active.Load() {
			state = "active"
		}
		messages := []any{syntheticPackMessage(newPackMessageID, "MLB", "700", "12345", "987654")}
		if nextBuyer.Load() {
			seller := syntheticPackMessage(sellerCenterID, "MLB", "700", "987654", "12345")
			seller["text"] = "different reply sent directly in seller center"
			seller["message_date"] = map[string]string{"created": "2026-12-11T00:00:00Z", "read": ""}
			next := syntheticPackMessage(nextBuyerID, "MLB", "700", "12345", "987654")
			next["text"] = "new message from buyer"
			next["message_date"] = map[string]string{"created": "2026-12-12T00:00:00Z"}
			messages = append(messages, seller, next)
		}
		if sellerOnly.Load() {
			seller := syntheticPackMessage(sellerOnlyID, "MLB", "700", "987654", "12345")
			seller["text"] = "seller center follow-up without a buyer notification"
			seller["message_date"] = map[string]string{"created": "2026-12-11T12:00:00Z", "read": ""}
			messages = append(messages, seller)
		}
		json.NewEncoder(w).Encode(map[string]any{"paging": map[string]int{"offset": 0, "limit": 30, "total": len(messages)}, "conversation_status": map[string]string{"status": state, "path": "/packs/700/seller/987654"}, "messages": messages})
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
	if err := send(); !errors.Is(err, ErrPackConversationBlocked) {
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
	nextBuyer.Store(true)
	// Only the incoming message has a notification. The seller-center reply
	// is genuinely co-read from the canonical pack, not invented as unread.
	job := c.job(messageTopic, nextBuyerID, "987654")
	res, err := c.prepare(t, job)
	if err != nil || res.ResourceID != nextBuyerID {
		t.Fatalf("incoming notification did not resolve: %+v, %v", res, err)
	}
	if err = c.apply(t, res); err != nil {
		t.Fatal(err)
	}
	checkBothDirections := func(stage string, wantFollowUp bool) {
		t.Helper()
		before := len(c.calls())
		page, err = c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
		wantCount := 3
		if wantFollowUp {
			wantCount++
		}
		if err != nil || len(page.Items) != wantCount || len(c.calls()) != before {
			t.Fatalf("%s: unexpected cached messages or upstream traffic: %+v, %v", stage, page.Items, err)
		}
		if wantFollowUp {
			followUp := page.Items[1]
			if followUp.ResourceID != sellerOnlyID || followUp.Direction != "outgoing" || followUp.Body != "seller center follow-up without a buyer notification" {
				t.Fatalf("%s: seller-only message not imported by refresh: %+v", stage, followUp)
			}
		}
		buyer, seller, original := page.Items[0], page.Items[wantCount-2], page.Items[wantCount-1]
		if buyer.ResourceID != nextBuyerID || buyer.Direction != "incoming" || buyer.Body != "new message from buyer" ||
			seller.ResourceID != sellerCenterID || seller.Direction != "outgoing" || seller.Body != "different reply sent directly in seller center" ||
			original.ResourceID != newPackMessageID || buyer.ReplyState != "unknown" || buyer.CanReply || posts.Load() != 1 {
			t.Fatalf("%s: synchronization lost a direction or changed the unknown-send guard: %+v; POSTs=%d", stage, page.Items, posts.Load())
		}
	}
	checkBothDirections("notification", false)
	sellerOnly.Store(true)
	checkBothDirections("before open-time refresh", false)
	for range 2 {
		if _, err = c.service.RefreshAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", ""); err != nil {
			t.Fatal(err)
		}
		checkBothDirections("open-time refresh", true)
	}
	reply.Resource, reply.Checked = page.Items[0].ResourceID, page.Items[0].CheckedAt
	if err := send(); !errors.Is(err, ErrReplyUnknown) || posts.Load() != 1 {
		t.Fatalf("the new buyer turn must not reopen ambiguous sends: %v, POSTs=%d", err, posts.Load())
	}
	target := reply.AfterSalesTarget
	for _, bad := range []string{"0", "eeeeeeeeeeeeeeee"} {
		target.Resource = bad
		if err := c.service.RecheckAfterSalesReply(ctx, c.owner, "message", target); !errors.Is(err, ErrInvalidAfterSalesFilter) {
			t.Fatalf("invalid pack identifier was accepted: %q, %v", bad, err)
		}
	}
	target.Resource = "700"
	if err := c.service.RecheckAfterSalesReply(ctx, c.owner, "message", target); !errors.Is(err, ErrReplyUnknown) || posts.Load() != 1 {
		t.Fatalf("numeric pack recheck must be read-only: %v, POSTs=%d", err, posts.Load())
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
			if historyMode.Load() == 1 || historyMode.Load() == 3 {
				old["message_date"] = map[string]string{"created": "2026-12-09T00:00:00Z"}
			}
			if historyMode.Load() == 3 {
				old["status"] = "pending_translation"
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
	historyMode.Store(2)
	if err := c.service.ReplyAfterSales(ctx, c.owner, reply); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 0 {
		t.Fatalf("timestamp tie: %v, POSTs=%d", err, posts.Load())
	}
	historyMode.Store(3)
	if err := c.service.ReplyAfterSales(ctx, c.owner, reply); !errors.Is(err, ErrReplyTranslationPending) || posts.Load() != 0 {
		t.Fatalf("pending translation: %v, POSTs=%d", err, posts.Load())
	}
	// An available identical reply strictly before this new buyer turn
	// must not stop its new POST or count as its readback.
	historyMode.Store(1)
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

func TestAfterSalesQuestionReplyRecoveryPostgres(t *testing.T) {
	for _, failure := range []string{"reset", "timeout_external_same_text", "proxy", "503", "202"} {
		t.Run(failure, func(t *testing.T) {
			var posts atomic.Int32
			var visible atomic.Bool
			c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts.Add(1)
					switch failure {
					case "reset":
						panic(http.ErrAbortHandler)
					case "timeout_external_same_text":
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
			if failure == "timeout_external_same_text" {
				c.service.client = &http.Client{Timeout: 250 * time.Millisecond}
			}
			reply := AfterSalesReply{AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", "123"}, Kind: "question", Text: " one\r\ntwo ", Confirmed: true, Checked: checked}
			if failure == "503" {
				if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "read_only", true); err != nil {
					t.Fatal(err)
				}
				if err := c.service.ReplyAfterSales(ctx, c.owner, reply); !errors.Is(err, ErrStoreReadOnly) || posts.Load() != 0 {
					t.Fatalf("protected reply sent: %v posts=%d", err, posts.Load())
				}
				if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "read_only", false); err != nil {
					t.Fatal(err)
				}
			}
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
			// The timeout fixture records no upstream write. This answer can be
			// added independently by a seller using Seller Center.
			visible.Store(true)
			if failure == "202" {
				if _, err = c.db.Exec(ctx, "UPDATE app.after_sales_replies SET state='unknown',checks=6,retry_at=NULL WHERE store_id=$1", c.store); err != nil {
					t.Fatal(err)
				}
				if err = fresh.RecheckAfterSalesReply(ctx, "00000000-0000-4000-8000-000000000001", "question", reply.AfterSalesTarget); !errors.Is(err, ErrReplyUnknown) {
					t.Fatal("foreign owner", err)
				}
				wrong := ReplyDraftEvidence{Revision: reply.Resource, ContentHash: fmt.Sprintf("%x", replyHash("different reply"))}
				before := len(c.calls())
				if err = fresh.RecheckAfterSalesReply(ctx, c.owner, "question", reply.AfterSalesTarget, wrong); !errors.Is(err, ErrReplyUnknown) || len(c.calls()) != before {
					t.Fatal("unrelated local draft reached manual readback", err)
				}
				proof := ReplyDraftEvidence{Revision: reply.Resource, ContentHash: fmt.Sprintf("%x", replyHash(reply.Text))}
				if err = fresh.RecheckAfterSalesReply(ctx, c.owner, "question", reply.AfterSalesTarget, proof); err != nil {
					t.Fatal("matching manual recovery after exhaustion", err)
				}
				before = len(c.calls())
				if err = fresh.RecheckAfterSalesReply(ctx, c.owner, "question", reply.AfterSalesTarget, proof); err != nil || len(c.calls()) != before {
					t.Fatal("matching already-accepted local receipt must not issue another GET", err)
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
			if failure == "timeout_external_same_text" {
				fresh.cfg.AfterSalesAnswersEnabled = true
				if err := fresh.ReplyAfterSales(ctx, c.owner, reply); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 1 {
					t.Fatalf("external answer must never trigger a second POST: %v, posts=%d", err, posts.Load())
				}
			}
		})
	}
}

// Model the committed reservation after the process exits before dispatch.
// Recovery has no evidence of an answer and must not be a sender.
func TestAfterSalesQuestionRecoveryBeforeDispatchPostgres(t *testing.T) {
	var posts, gets atomic.Int32
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/marketplace/questions/123" {
			gets.Add(1)
			fmt.Fprint(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"UNANSWERED","hold":false,"deleted_from_listing":false,"date_created":"2026-11-20T00:00:00Z"}`)
			return
		}
		if r.Method == "POST" {
			posts.Add(1)
		}
		t.Error("recovery made an unexpected platform request")
		http.NotFound(w, r)
	})
	ctx := t.Context()
	checked := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := c.db.Exec(ctx, `INSERT INTO app.meli_customer_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,body,created_at,checked_at)
 VALUES($1,$2,$3,'987654','MLB','marketplace_questions','123','CBT123','UNANSWERED','question',now(),$4)`, c.store, c.owner, c.parent, checked); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(ctx, `INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state,content_hash,source_hash,retry_at)
 VALUES($1,$2,'MLB','987654','question','123','123','reserved',$3,$4,now())`, c.store, c.owner, replyHash("reply"), replyHash("CBT123\x00question")); err != nil {
		t.Fatal(err)
	}
	if err := c.service.RecoverReply(ctx); !errors.Is(err, ErrReplyUnknown) {
		t.Fatal(err)
	}
	var state string
	if err := c.db.QueryRow(ctx, `SELECT state FROM app.after_sales_replies WHERE store_id=$1`, c.store).Scan(&state); err != nil || state != "unknown" || gets.Load() != 1 || posts.Load() != 0 {
		t.Fatalf("state=%s, GET=%d, POST=%d, err=%v", state, gets.Load(), posts.Load(), err)
	}
	c.service.cfg.AfterSalesAnswersEnabled = true
	reply := AfterSalesReply{AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", "123"}, Kind: "question", Text: "retry", Confirmed: true, Checked: checked}
	if err := c.service.ReplyAfterSales(ctx, c.owner, reply); !errors.Is(err, ErrReplyUnknown) || posts.Load() != 0 {
		t.Fatalf("ambiguous reservation was replayed: %v, POST=%d", err, posts.Load())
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

func TestStorePauseRefundsReplyRecoveryLeasePostgres(t *testing.T) {
	c := newNotificationCase(t, func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, `{"id":123,"seller_id":987654,"site_id":"MLB","item_id":"CBT123","text":"question","status":"ANSWERED","answer":{"text":"answer","status":"ACTIVE"},"date_created":"2026-11-20T00:00:00Z"}`)
	})
	ctx := t.Context()
	r := AfterSalesReply{AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", "123"}, Kind: "question"}
	var lease time.Time
	if err := c.db.QueryRow(ctx, `INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state,checks,retry_at,source_hash,content_hash,check_reason)
 VALUES($1,$2,'MLB','987654','question','123','123','verifying',6,now()+interval '1 minute',$3,$4,'not_observed') RETURNING retry_at`, c.store, c.owner, replyHash("CBT123\x00question"), replyHash("answer")).Scan(&lease); err != nil {
		t.Fatal(err)
	}
	r.checkLeaseUntil = &lease
	if _, err := c.service.updateStoreOperationPreference(ctx, c.owner, c.store, false, false); err != nil {
		t.Fatal(err)
	}
	if err := c.service.deferUnsentReplyCheck(ctx, c.owner, r, "123", 1, 6, ErrStoreOperationsPaused); !errors.Is(err, ErrStoreOperationsPaused) {
		t.Fatal(err)
	}
	var state, reason string
	var checks int
	var retry *time.Time
	if err := c.db.QueryRow(ctx, "SELECT state,checks,retry_at,check_reason FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&state, &checks, &retry, &reason); err != nil || state != "unknown" || checks != 5 || retry == nil || reason != "not_observed" || len(c.calls()) != 0 {
		t.Fatal(state, checks, retry, reason, err, len(c.calls()))
	}
	// Same count can recur after refund; the old lease may never settle it.
	if _, err := c.db.Exec(ctx, "UPDATE app.after_sales_replies SET state='verifying',checks=6,retry_at=$2::timestamptz+interval '1 minute' WHERE store_id=$1", c.store, lease); err != nil {
		t.Fatal(err)
	}
	if err := c.service.deferUnsentReplyCheck(ctx, c.owner, r, "123", 1, 6, ErrStoreOperationsPaused); !errors.Is(err, ErrReplyUnknown) {
		t.Fatal("stale refund", err)
	}
	if err := c.service.finishReply(ctx, c.owner, r, "123", "123", 1, 6, "accepted"); !errors.Is(err, ErrReplyUnknown) {
		t.Fatal("stale finish", err)
	}
	if err := c.db.QueryRow(ctx, "SELECT state,checks FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&state, &checks); err != nil || state != "verifying" || checks != 6 {
		t.Fatal(state, checks, err)
	}
	if _, err := c.service.updateStoreOperationPreference(ctx, c.owner, c.store, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(ctx, "UPDATE app.after_sales_replies SET state='unknown',checks=5,retry_at=now() WHERE store_id=$1", c.store); err != nil {
		t.Fatal(err)
	}
	if err := c.service.RecoverReply(ctx); err != nil {
		t.Fatal("resume", err)
	}
	if err := c.db.QueryRow(ctx, "SELECT state,checks FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&state, &checks); err != nil || state != "accepted" || checks != 6 || len(c.calls()) != 1 {
		t.Fatal(state, checks, len(c.calls()), err)
	}
}

func TestRecoverReplyUnverifiedOwnerScopeDoesNotDispatchPostgres(t *testing.T) {
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("scope error dispatched platform request")
		http.NotFound(w, r)
	})
	ctx := t.Context()
	other := "62995500-0000-4000-8000-000000000001"
	if _, err := c.db.Exec(ctx, `INSERT INTO app.users(id) VALUES($1) ON CONFLICT DO NOTHING`, other); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = c.db.Exec(ctx, `DELETE FROM app.after_sales_replies WHERE owner_user_id=$1`, other)
		_, _ = c.db.Exec(ctx, `DELETE FROM app.users WHERE id=$1`, other)
	}()
	if _, err := c.db.Exec(ctx, `INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state,content_hash,source_hash,retry_at) VALUES($1,$2,'MLB','987654','question','991','991','unknown',$3,$4,now())`, c.store, other, replyHash("reply"), replyHash("CBT991")); err != nil {
		t.Fatal(err)
	}
	if err := c.service.RecoverReply(ctx); !errors.Is(err, ErrReplyUnknown) {
		t.Fatal(err)
	}
	var state, reason string
	if err := c.db.QueryRow(ctx, `SELECT state,check_reason FROM app.after_sales_replies WHERE store_id=$1 AND owner_user_id=$2`, c.store, other).Scan(&state, &reason); err != nil || state != "unknown" || reason != "read_permit_unverified" || len(c.calls()) != 0 {
		t.Fatal("unverified scope not held", err)
	}
}

func TestRecoverReplyLocalPermitFailureRefundsAttemptPostgres(t *testing.T) {
	for _, manual := range []bool{false, true} {
		t.Run(fmt.Sprintf("manual_%t", manual), func(t *testing.T) {
			c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("recovery must never dispatch a POST")
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			})
			ctx := t.Context()
			target := AfterSalesTarget{c.store, "MLB", "987654", "123"}
			if _, err := c.db.Exec(ctx, `INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state,checks,manual_checks,last_manual_check_at,last_manual_check_state,retry_at,source_hash,content_hash,check_reason)
 VALUES($1,$2,'MLB','987654','question','123','123','unknown',5,2,now()-interval '2 minutes','unknown',now(),$3,$4,'not_observed')`, c.store, c.owner, replyHash("CBT123\x00question"), replyHash("answer")); err != nil {
				t.Fatal(err)
			}
			// The claim query uses operations/messages flags only; make the actual
			// later local permit SELECT fail, without failing claim or settlement.
			if _, err := c.db.Exec(ctx, "ALTER TABLE app.meli_store_connections RENAME COLUMN read_only_protection TO reply_test_read_only_unavailable"); err != nil {
				t.Fatal(err)
			}
			var recoveryErr error
			func() {
				defer func() {
					if _, err := c.db.Exec(ctx, "ALTER TABLE app.meli_store_connections RENAME COLUMN reply_test_read_only_unavailable TO read_only_protection"); err != nil {
						t.Fatal(err)
					}
				}()
				if manual {
					recoveryErr = c.service.RecheckAfterSalesReply(ctx, c.owner, "question", target)
				} else {
					recoveryErr = c.service.RecoverReply(ctx)
				}
			}()
			if !errors.Is(recoveryErr, ErrReplyUnknown) || len(c.calls()) != 0 {
				t.Fatalf("local failure dispatched or misclassified: %v", recoveryErr)
			}
			var state, reason, last string
			var checks, manualChecks int
			var retry, manualAt *time.Time
			if err := c.db.QueryRow(ctx, `SELECT state,checks,manual_checks,retry_at,check_reason,last_manual_check_state,last_manual_check_at FROM app.after_sales_replies WHERE store_id=$1`, c.store).Scan(&state, &checks, &manualChecks, &retry, &reason, &last, &manualAt); err != nil || state != "unknown" || checks != 5 || manualChecks != 2 || retry == nil || time.Until(*retry) < 50*time.Second || time.Until(*retry) > 65*time.Second || reason != "not_observed" || last != "unknown" {
				t.Fatalf("local failure consumed receipt budget: %s %d %d %v %s %s %v", state, checks, manualChecks, retry, reason, last, err)
			}
			if manual && (manualAt == nil || time.Since(*manualAt) > 10*time.Second) {
				t.Fatal("manual cooldown lost")
			}
			if manual {
				recoveryErr = c.service.RecheckAfterSalesReply(ctx, c.owner, "question", target)
			} else {
				recoveryErr = c.service.RecoverReply(ctx)
			}
			if (manual && !errors.Is(recoveryErr, ErrReplyUnknown)) || (!manual && recoveryErr != nil) || len(c.calls()) != 0 {
				t.Fatal("local retry bypassed cooldown", recoveryErr)
			}
			// Once due again, a genuine provider GET failure retains the existing
			// counting behavior; the original unknown POST is never sent again.
			if _, err := c.db.Exec(ctx, "UPDATE app.after_sales_replies SET retry_at=now(),last_manual_check_at=now()-interval '2 minutes' WHERE store_id=$1", c.store); err != nil {
				t.Fatal(err)
			}
			if manual {
				recoveryErr = c.service.RecheckAfterSalesReply(ctx, c.owner, "question", target)
			} else {
				recoveryErr = c.service.RecoverReply(ctx)
			}
			wantManual := 2
			if manual {
				wantManual = 3
			}
			if !errors.Is(recoveryErr, ErrReplyUnknown) || len(c.calls()) != 1 {
				t.Fatalf("actual readback missing: %v calls=%d", recoveryErr, len(c.calls()))
			}
			if err := c.db.QueryRow(ctx, "SELECT state,checks,manual_checks,retry_at FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&state, &checks, &manualChecks, &retry); err != nil || state != "unknown" || checks != 6 || manualChecks != wantManual || retry != nil {
				t.Fatalf("actual provider failure did not spend the last check: %v %s %d %d", err, state, checks, manualChecks)
			}
		})
	}
}

func TestRecoverReplyFinalPermitFailureRefundsAttemptPostgres(t *testing.T) {
	for _, kind := range []string{"question", "message"} {
		t.Run(kind, func(t *testing.T) {
			c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("recovery resent POST")
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			})
			ctx := t.Context()
			if _, err := c.db.Exec(ctx, `INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state,checks,manual_checks,last_manual_check_at,last_manual_check_state,retry_at,source_hash,content_hash,check_reason)
 VALUES($1,$2,'MLB','987654',$3,'123','123','unknown',5,2,now()-interval '2 minutes','unknown',now(),$4,$5,'not_observed')`, c.store, c.owner, kind, replyHash("source"), replyHash("answer")); err != nil {
				t.Fatal(err)
			}
			// Reach the actual order pacing gate (only after the first permit,
			// authorization snapshot and scope checks), then fail the second SELECT.
			c.service.orderNextRequest = time.Now().Add(3 * time.Second)
			result := make(chan error, 1)
			go func() { result <- c.service.RecoverReply(ctx) }()
			deadline := time.Now().Add(2 * time.Second)
			for {
				c.service.orderRequests.mu.Lock()
				busy := c.service.orderRequests.busy
				c.service.orderRequests.mu.Unlock()
				if busy {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("readback never reached pacing after first permit")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if _, err := c.db.Exec(ctx, "ALTER TABLE app.meli_store_connections RENAME COLUMN read_only_protection TO reply_test_final_read_unavailable"); err != nil {
				t.Fatal(err)
			}
			restored := false
			defer func() {
				if !restored {
					_, _ = c.db.Exec(ctx, "ALTER TABLE app.meli_store_connections RENAME COLUMN reply_test_final_read_unavailable TO read_only_protection")
				}
			}()
			if err := <-result; !errors.Is(err, ErrReplyUnknown) || len(c.calls()) != 0 {
				t.Fatalf("final permit did not hold unknown before dispatch: %v, requests=%d", err, len(c.calls()))
			}
			if _, err := c.db.Exec(ctx, "ALTER TABLE app.meli_store_connections RENAME COLUMN reply_test_final_read_unavailable TO read_only_protection"); err != nil {
				t.Fatal(err)
			}
			restored = true
			var state, reason string
			var checks, manual int
			var retry *time.Time
			if err := c.db.QueryRow(ctx, "SELECT state,checks,manual_checks,retry_at,check_reason FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&state, &checks, &manual, &retry, &reason); err != nil || state != "unknown" || checks != 5 || manual != 2 || retry == nil || reason != "not_observed" {
				t.Fatalf("final local permit consumed budget: %v %s %d %d %s", err, state, checks, manual, reason)
			}
			if _, err := c.db.Exec(ctx, "UPDATE app.after_sales_replies SET retry_at=now() WHERE store_id=$1", c.store); err != nil {
				t.Fatal(err)
			}
			if err := c.service.RecoverReply(ctx); !errors.Is(err, ErrReplyUnknown) || len(c.calls()) != 1 {
				t.Fatalf("provider error not dispatched once: %v calls=%d", err, len(c.calls()))
			}
			if err := c.db.QueryRow(ctx, "SELECT state,checks,retry_at FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&state, &checks, &retry); err != nil || state != "unknown" || checks != 6 || retry != nil {
				t.Fatalf("provider failure lost actual budget: %v %s %d", err, state, checks)
			}
		})
	}
}
