package meli

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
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
	if _, err := c.service.updateStoreOperationPreference(ctx, c.owner, c.store, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := open(); !errors.Is(err, ErrStoreMessagesPaused) || !errors.Is(err, ErrAfterSalesOpenNotDispatched) || len(c.calls()) != 0 {
		t.Fatalf("paused open: %v", err)
	}
	if _, err := c.service.updateStoreOperationPreference(ctx, c.owner, c.store, true, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "read_only", true); err != nil {
		t.Fatal(err)
	}
	if _, err := open(); !errors.Is(err, ErrStoreReadOnly) || !errors.Is(err, ErrAfterSalesOpenNotDispatched) || errors.Is(err, ErrAfterSalesOpenUnknown) || len(c.calls()) != 0 {
		t.Fatalf("protected open sent: %v", err)
	}
	protected, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || protected.CanOpen || len(c.calls()) != 0 {
		t.Fatalf("protected local list: %+v %v", protected, err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "read_only", false); err != nil {
		t.Fatal(err)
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

func TestAfterSalesOpenDispatchClassificationPostgres(t *testing.T) {
	var mode atomic.Int32
	var revoke atomic.Value
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/messages/packs/700" {
			t.Error("unexpected provider request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch mode.Load() {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 3:
			panic(http.ErrAbortHandler)
		case 4:
			_, _ = w.Write([]byte("{"))
		case 5:
			revoke.Load().(func())()
			fakeMessagePage(w, 0, 30, 1, syntheticPackMessage(newPackMessageID, "MLB", "700", "12345", "987654"))
		default:
			fakeMessagePage(w, 0, 30, 1, syntheticPackMessage(newPackMessageID, "MLB", "700", "12345", "987654"))
		}
	})
	ctx := t.Context()
	seedMessageOrder(t, c, "MLB", "700")
	c.service.cfg.AfterSalesExplicitOpenEnabled = true
	open := func() error {
		_, err := c.service.OpenAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700")
		return err
	}
	checkNoDispatch := func(err error, cause error) {
		t.Helper()
		if !errors.Is(err, ErrAfterSalesOpenNotDispatched) || errors.Is(err, ErrAfterSalesOpenUnknown) ||
			(cause != nil && !errors.Is(err, cause)) || len(c.calls()) != 0 {
			t.Fatalf("not-dispatched call classified incorrectly: %v calls=%d", err, len(c.calls()))
		}
	}
	setMarkets := func(markets string) {
		t.Helper()
		if _, err := c.db.Exec(ctx, "UPDATE app.meli_store_connections SET marketplaces=$2::jsonb WHERE id=$1", c.store, markets); err != nil {
			t.Fatal(err)
		}
	}
	correct := `[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]`
	for _, markets := range []string{
		`[{"user_id":987654,"site_id":"MLM","logistic_type":"remote"}]`,
		`[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987654,"site_id":"MLM","logistic_type":"remote"}]`,
	} {
		setMarkets(markets)
		page, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
		if err != nil || page.CanOpen || len(c.calls()) != 0 {
			t.Fatalf("stale or ambiguous mapping advertised open: %+v %v", page, err)
		}
		checkNoDispatch(open(), ErrSiteNotAuthorized)
	}
	setMarkets(correct)
	if _, err := c.db.Exec(ctx, `INSERT INTO app.meli_orders
(store_id,site_id,logistic_type,seller_id,order_id,pack_id,status,currency_id,total_amount,date_created,last_updated)
VALUES($1,'MLM','remote','987655','701','700','paid','USD',1,now(),now())`, c.store); err != nil {
		t.Fatal(err)
	}
	ambiguous, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || ambiguous.CanOpen || len(c.calls()) != 0 {
		t.Fatalf("ambiguous local pack advertised open: %+v %v", ambiguous, err)
	}
	checkNoDispatch(open(), ErrSiteNotAuthorized)
	if _, err := c.db.Exec(ctx, "DELETE FROM app.meli_orders WHERE store_id=$1 AND site_id='MLM' AND order_id='701'", c.store); err != nil {
		t.Fatal(err)
	}
	page, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || !page.CanOpen || len(c.calls()) != 0 {
		t.Fatalf("current exact mapping should advertise open without provider read: %+v %v", page, err)
	}
	if err := c.service.orderRequests.acquire(ctx, false); err != nil {
		t.Fatal(err)
	}
	err = open()
	c.service.orderRequests.Unlock()
	checkNoDispatch(err, ErrOrderBusy)

	c.service.orderRetryUntil = time.Now().Add(time.Minute)
	err = open()
	c.service.orderRetryUntil = time.Time{}
	checkNoDispatch(err, nil)
	var limited *OrderRateLimitError
	if !errors.As(err, &limited) {
		t.Fatalf("local cooldown cause lost: %v", err)
	}

	c.service.cfg.ClientID = c.store
	defer func() {
		_, _ = c.db.Exec(context.Background(), "DELETE FROM app.meli_order_read_coordination WHERE application_id=$1", c.store)
	}()
	if err := c.service.EnableSharedOrderCoordination(ctx); err != nil {
		t.Fatal(err)
	}
	release, err := c.service.beginSharedOrderRead(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = open()
	if releaseErr := release(); releaseErr != nil {
		t.Fatal(releaseErr)
	}
	checkNoDispatch(err, ErrOrderBusy)
	// The independent rate limiter behavior below is deterministic, with no
	// durable shared cooldown floor after the synthetic provider 429.
	c.service.sharedOrderCoordination = false
	revoke.Store(func() {
		_, err := c.db.Exec(ctx, "UPDATE app.meli_store_connections SET marketplaces='[]'::jsonb WHERE id=$1", c.store)
		if err != nil {
			t.Error(err)
		}
	})
	for i := int32(1); i <= 5; i++ {
		mode.Store(i)
		err := open()
		if !errors.Is(err, ErrAfterSalesOpenUnknown) || errors.Is(err, ErrAfterSalesOpenNotDispatched) ||
			len(c.calls()) != int(i) || c.count(t, "SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1", c.store) != 0 {
			t.Fatalf("attempted or cache-failed call misclassified as safe: mode=%d err=%v", i, err)
		}
		if i == 1 && !errors.As(err, &limited) {
			t.Fatalf("provider cooldown cause lost: %v", err)
		}
	}
	setMarkets(correct)
	mode.Store(0)
	if err := open(); err != nil || len(c.calls()) != 6 {
		t.Fatalf("manual explicit open should succeed after locally resolved condition: %v", err)
	}
}
