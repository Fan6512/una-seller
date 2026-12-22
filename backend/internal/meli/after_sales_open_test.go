package meli

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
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
	if result, err := c.prepare(t, c.job(messageTopic, newPackMessageID, "987654")); !errors.Is(err, ErrAfterSalesSyncDisabled) || result.Apply != nil {
		t.Fatalf("background should not read pack: %v", err)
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
	mode.Store(0)
	for i := 0; i < 2; i++ {
		result, err := open()
		if err != nil || result.ReplyPreflightEligible || result.HistoryPartial {
			t.Fatalf("manual open: %+v %v", result, err)
		}
	}
	page, err = c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || len(c.calls()) != 6 || len(page.Items) != 2 || page.Items[0].CanReply || page.Items[1].CanReply {
		t.Fatalf("cached read or dedup failed: %+v %v", page, err)
	}
}
