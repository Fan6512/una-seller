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
			w.WriteHeader(201)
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
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if err := send(); !errors.Is(err, ErrReplyUnknown) || posts.Load() != 1 {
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
	for range 2 {
		if err := send(); !errors.Is(err, ErrReplyUnknown) {
			t.Fatal(err)
		}
	}
	if posts.Load() != 1 {
		t.Fatal("ambiguous reply replayed", posts.Load())
	}
}
