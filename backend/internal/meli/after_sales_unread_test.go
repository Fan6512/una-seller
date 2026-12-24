package meli

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
)

func TestAfterSalesUnreadInventoryIdentity(t *testing.T) {
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{`{"userId":987654,"results":[{"resource":"/packs/700","count":1}]}`, true},
		{`{"userId":"987654","results":[{"resource":"/packs/700","count":1}]}`, true},
		{`{"userId":0,"results":[{"resource":"/packs/700","count":1}]}`, true},
		{`{"userId":"0","results":[{"resource":"/packs/700","count":1}]}`, false},
		{`{"results":[{"resource":"/packs/700","count":1}]}`, false},
		{`{"userId":null,"results":[{"resource":"/packs/700","count":1}]}`, false},
		{`{"userId":987655,"results":[{"resource":"/packs/700","count":1}]}`, false},
		{`{"userId":0,"results":[{"resource":"/packs/700","count":0}]}`, false},
		{`{"userId":0,"results":[{"resource":"/packs/700"}]}`, false},
		{`{"userId":0,"results":[{"resource":"/packs/700","count":1},{"resource":"/packs/700","count":2}]}`, false},
	} {
		var in unreadInventory
		if err := json.Unmarshal([]byte(tc.raw), &in); err != nil {
			t.Fatal(err)
		}
		_, _, err := unreadInventoryHints(in, "987654")
		if (err == nil) != tc.ok {
			t.Fatalf("identity or shape validation: %s %v", tc.raw, err)
		}
	}
}

func TestAfterSalesUnreadHintsPostgres(t *testing.T) {
	var mode atomic.Int32
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/messages/unread" ||
			r.URL.Query().Get("user_id") != "987654" || r.URL.Query().Get("tag") != "post_sale" ||
			r.URL.Query().Get("role") != "seller" || r.Header.Get("Authorization") == "" {
			t.Error("background fetched a body or used invalid scope")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch mode.Load() {
		case 1:
			w.WriteHeader(http.StatusForbidden)
		case 2:
			_, _ = w.Write([]byte(`{"userId":987655,"results":[{"resource":"/packs/700","count":99}]}`))
		case 3:
			_, _ = w.Write([]byte(`{"userId":0,"results":[]}`))
		case 4:
			_, _ = w.Write([]byte(`{"userId":0,"results":[{"resource":"/packs/799","count":5}]}`))
		default:
			_, _ = w.Write([]byte(`{"userId":0,"results":[{"resource":"/packs/700","count":3},{"resource":"/packs/799","count":5}]}`))
		}
	})
	seedMessageOrder(t, c, "MLB", "700")
	ctx := t.Context()
	c.service.cfg.AfterSalesExplicitOpenEnabled = true
	job := c.job(messageTopic, newPackMessageID, "987654")
	for i := 0; i < 2; i++ {
		result, err := c.prepare(t, job)
		if err != nil || !result.HintOnly || result.ResourceID != "" || result.SellerID != "987654" {
			t.Fatalf("hint must not claim message identity: %+v %v", result, err)
		}
		if err := c.apply(t, result); err != nil {
			t.Fatal(err)
		}
	}
	assertHints := func() {
		t.Helper()
		page, err := c.service.ListAfterSales(ctx, c.owner, "", "", "message", "", 50, "")
		if err != nil || len(page.Items) != 0 || len(page.UnreadHints) != 1 ||
			page.UnreadHints[0].PackID != "700" || page.UnreadHints[0].UnreadCount != 3 {
			t.Fatalf("wrong scoped hint or fake body: %+v %v", page, err)
		}
		foreign, err := c.service.ListAfterSales(ctx, "9f25a96b-321b-411b-bc4a-99fa9c65bf42", "", "", "message", "", 50, "")
		if err != nil || len(foreign.Items) != 0 || len(foreign.UnreadHints) != 0 {
			t.Fatalf("foreign owner hint exposed: %+v %v", foreign, err)
		}
	}
	assertHints()
	for i := int32(1); i <= 3; i++ {
		mode.Store(i)
		result, err := c.prepare(t, job)
		if err == nil || result.Apply != nil {
			t.Fatalf("unknown or failed hint snapshot accepted: %d", i)
		}
		if i == 3 && (!errors.Is(err, notifications.ErrMessageUnreadEmpty) || !errors.Is(err, notifications.ErrMessageOrderUnresolved)) {
			t.Fatalf("empty inventory should not confirm absence: %v", err)
		}
		assertHints()
	}
	mode.Store(4)
	unmatched, err := c.prepare(t, job)
	if err != nil || !unmatched.HintOnly {
		t.Fatalf("valid but unmatched index should reach local intersection: %v", err)
	}
	if err := c.apply(t, unmatched); !errors.Is(err, notifications.ErrMessageUnreadUnmatched) || !errors.Is(err, notifications.ErrMessageOrderUnresolved) {
		t.Fatalf("unmatched scope must stay retryable without confirming absence: %v", err)
	}
	assertHints()
	// A newer positive observation reappears after local acknowledgement.
	if _, err := c.db.Exec(ctx, "UPDATE app.meli_after_sales_unread_hints SET handled_at=observed_at WHERE store_id=$1", c.store); err != nil {
		t.Fatal(err)
	}
	page, err := c.service.ListAfterSales(ctx, c.owner, "", "", "message", "", 50, "")
	if err != nil || len(page.UnreadHints) != 0 {
		t.Fatalf("handled local hint should be hidden: %+v %v", page, err)
	}
	mode.Store(0)
	result, err := c.prepare(t, job)
	if err != nil || c.apply(t, result) != nil {
		t.Fatalf("new positive hint not applied: %v", err)
	}
	assertHints()
	if len(c.calls()) != 7 {
		t.Fatalf("readback or retry issued unexpected provider calls: %d", len(c.calls()))
	}
}
