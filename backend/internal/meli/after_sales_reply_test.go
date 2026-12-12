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
