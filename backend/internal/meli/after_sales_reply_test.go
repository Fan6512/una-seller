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
