package meli

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestAfterSalesExplicitOpenPostgres(t *testing.T) {
	var mode atomic.Int32
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/messages/packs/700" ||
			r.URL.RawQuery != "limit=30&offset=0" || r.Header.Get("Authorization") == "" {
			t.Error("unexpected provider request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		incoming := syntheticPackMessage(newPackMessageID, "MLB", "700", "12345", "987654")
		outgoing := syntheticPackMessage(oldPackMessageID, "MLB", "700", "987654", "12345")
		switch mode.Load() {
		case 1:
			w.WriteHeader(http.StatusForbidden)
		case 2:
			fakeMessagePage(w, 0, 30, 2, incoming, syntheticPackMessage(oldPackMessageID, "MLB", "701", "987654", "12345"))
		case 3:
			fakeMessagePage(w, 0, 30, 2, incoming, incoming)
		case 4:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			fakeMessagePage(w, 0, 30, 2, incoming, outgoing)
		}
	})
	seedMessageOrder(t, c, "MLB", "700")
	ctx := t.Context()
	if _, err := c.db.Exec(ctx, `INSERT INTO app.meli_after_sales_unread_hints(store_id,owner_user_id,parent_seller_id,site_id,seller_id,pack_id,unread_count,observed_at)
	VALUES($1,$2,$3,'MLB','987654','700',3,now()-interval '1 minute')`, c.store, c.owner, c.parent); err != nil {
		t.Fatal(err)
	}
	open := func() (AfterSalesRefreshResult, error) {
		return c.service.OpenAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700")
	}
	if _, err := open(); !errors.Is(err, ErrAfterSalesSyncDisabled) || len(c.calls()) != 0 {
		t.Fatalf("default gate: %v", err)
	}
	c.service.cfg.AfterSalesExplicitOpenEnabled = true
	// Even a stale legacy configuration must not open the previous route.
	c.service.cfg.AfterSalesConversationSyncEnabled = true
	c.service.cfg.AfterSalesPackRepliesEnabled = true
	if _, err := c.service.RefreshAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", ""); !errors.Is(err, ErrAfterSalesSyncDisabled) {
		t.Fatalf("legacy body read not fenced: %v", err)
	}
	page, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || !page.CanOpen || page.CanRefresh || len(c.calls()) != 0 || len(page.Items) != 0 {
		t.Fatalf("navigation called upstream or wrong capability: %+v %v", page, err)
	}
	for _, denied := range []struct{ owner, site, seller, pack string }{
		{"9f25a96b-321b-411b-bc4a-99fa9c65bf42", "MLB", "987654", "700"},
		{c.owner, "MLM", "987654", "700"},
		{c.owner, "MLB", "987655", "700"},
		{c.owner, "MLB", "987654", "799"},
	} {
		_, err := c.service.OpenAfterSalesConversation(ctx, denied.owner, c.store, denied.site, denied.seller, denied.pack)
		if !errors.Is(err, ErrSiteNotAuthorized) || len(c.calls()) != 0 {
			t.Fatalf("unproven pack called upstream: %v", err)
		}
	}
	for i := int32(1); i <= 4; i++ {
		mode.Store(i)
		if _, err := open(); err == nil {
			t.Fatalf("bad response accepted: %d", i)
		}
		if len(c.calls()) != int(i) || c.count(t, "SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1", c.store) != 0 {
			t.Fatalf("bad response triggered retry or exposed messages: %d", i)
		}
	}
	if c.count(t, "SELECT count(*) FROM app.meli_after_sales_unread_hints WHERE store_id=$1 AND handled_at IS NULL", c.store) != 1 {
		t.Fatal("uncertain reads hid an unread hint")
	}
	mode.Store(0)
	for i := 0; i < 2; i++ {
		result, err := open()
		if err != nil || result.ReplyPreflightEligible || result.HistoryPartial {
			t.Fatalf("manual open: %+v %v", result, err)
		}
	}
	if c.count(t, "SELECT count(*) FROM app.meli_after_sales_unread_hints WHERE store_id=$1 AND handled_at IS NOT NULL AND unread_count=3", c.store) != 1 {
		t.Fatal("successful open must acknowledge only the local hint without changing its observed count")
	}
	page, err = c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || len(c.calls()) != 6 || len(page.Items) != 2 || page.Items[0].CanReply || page.Items[1].CanReply {
		t.Fatalf("cached read or dedup failed: %+v %v", page, err)
	}
}
