package meli

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
)

const newPackMessageID = "aaaaaaaaaaaaaaaa"
const oldPackMessageID = "bbbbbbbbbbbbbbbb"

func syntheticPackMessage(id, site, pack, from, to string) map[string]any {
	return map[string]any{"id": id, "site_id": site, "status": "AVAILABLE", "text": "synthetic content",
		"from": map[string]string{"user_id": from}, "to": map[string]string{"user_id": to},
		"message_date":      map[string]string{"created": "2026-12-10T00:00:00Z", "read": ""},
		"message_resources": []map[string]string{{"name": "packs", "id": pack}, {"name": "sellers", "id": "987654"}}}
}

func assertReadOnlyPackRequest(t *testing.T, w http.ResponseWriter, r *http.Request, pack string) bool {
	t.Helper()
	if r.Method == http.MethodGet && r.URL.Path == "/messages/packs/"+pack+"/sellers/987654" &&
		r.URL.Query().Get("mark_as_read") == "false" && r.URL.Query().Get("tag") == "post_sale" &&
		r.Header.Get("Authorization") != "" {
		return true
	}
	t.Error("unexpected request or missing no-read-receipt guard")
	w.WriteHeader(http.StatusBadRequest)
	return false
}

func fakeMessagePage(w http.ResponseWriter, offset, limit, total int, messages ...map[string]any) {
	if messages == nil {
		messages = []map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"paging": map[string]int{"offset": offset, "limit": limit, "total": total}, "messages": messages,
	})
}

func seedMessageOrder(t *testing.T, c notificationCase, site, pack string) {
	t.Helper()
	_, err := c.db.Exec(t.Context(), `INSERT INTO app.meli_orders
(store_id,site_id,logistic_type,seller_id,order_id,pack_id,status,currency_id,total_amount,date_created,last_updated)
VALUES($1,$2,'remote','987654',$3,$3,'paid','USD',1,now(),now())`, c.store, site, pack)
	if err != nil {
		t.Fatal(err)
	}
}

func TestAfterSalesRefreshInitialLocalUnknownAndTwoPageBackfillPostgres(t *testing.T) {
	var badTail atomic.Bool
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if !assertReadOnlyPackRequest(t, w, r, "700") {
			return
		}
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if offset == 0 {
			fakeMessagePage(w, 0, 1, 2, syntheticPackMessage(newPackMessageID, "MLB", "700", "12345", "987654"))
		} else {
			pack := "700"
			if badTail.Load() {
				pack = "701"
			}
			fakeMessagePage(w, 1, 1, 2, syntheticPackMessage(oldPackMessageID, "MLB", pack, "987654", "12345"))
		}
	})
	seedMessageOrder(t, c, "MLB", "700")
	ctx := t.Context()
	refresh := func() error {
		_, err := c.service.RefreshAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", "")
		return err
	}
	if err := refresh(); !errors.Is(err, ErrAfterSalesSyncDisabled) || len(c.calls()) != 0 {
		t.Fatalf("default gate did not fail closed: %v", err)
	}
	c.service.cfg.AfterSalesConversationSyncEnabled = true
	for _, denied := range []struct{ owner, site, seller, pack string }{
		{"9f25a96b-321b-411b-bc4a-99fa9c65bf42", "MLB", "987654", "700"},
		{c.owner, "MLB", "987654", "799"},
		{c.owner, "MLM", "987654", "700"},
		{c.owner, "MLB", "987655", "700"},
	} {
		_, err := c.service.RefreshAfterSalesConversation(ctx, denied.owner, c.store, denied.site, denied.seller, denied.pack, "")
		if !errors.Is(err, ErrSiteNotAuthorized) || len(c.calls()) != 0 {
			t.Fatalf("invalid scope contacted upstream or returned %v", err)
		}
	}
	if _, err := c.service.updateStoreOperationPreference(ctx, c.owner, c.store, false, false); err != nil {
		t.Fatal(err)
	}
	if err := refresh(); !errors.Is(err, ErrStoreOperationsPaused) || len(c.calls()) != 0 {
		t.Fatalf("paused refresh: %v", err)
	}
	if _, err := c.service.updateStoreOperationPreference(ctx, c.owner, c.store, false, true); err != nil {
		t.Fatal(err)
	}
	badTail.Store(true)
	if err := refresh(); !errors.Is(err, notifications.ErrScope) {
		t.Fatalf("mismatched tail should fail: %v", err)
	}
	page, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || !page.CanRefresh || len(page.Items) != 0 || len(c.calls()) != 2 {
		t.Fatalf("partial failed refresh wrote data or local GET called upstream: %+v %v", page, err)
	}
	badTail.Store(false)
	for i := 0; i < 2; i++ {
		if err := refresh(); err != nil {
			t.Fatal(err)
		}
	}
	page, err = c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || len(page.Items) != 2 || len(c.calls()) != 6 {
		t.Fatalf("wrong local cache after refresh/replay: %+v %v", page, err)
	}
	if page.Items[0].Direction != "outgoing" || page.Items[1].Direction != "incoming" || page.Items[0].Body != "synthetic content" {
		t.Fatalf("did not save both visible directions: %+v", page)
	}
	badTail.Store(true)
	if err := refresh(); !errors.Is(err, notifications.ErrScope) {
		t.Fatalf("invalid response should not replace a populated cache: %v", err)
	}
	after, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
	if err != nil || len(after.Items) != 2 || !after.Items[0].CheckedAt.Equal(page.Items[0].CheckedAt) ||
		!after.Items[1].CheckedAt.Equal(page.Items[1].CheckedAt) {
		t.Fatalf("incomplete refresh changed the populated cache: %+v %v", after, err)
	}
}

func TestAfterSalesWebhookDiscoversOnlyLocalPackAndVerifiesMessageBeforeCommitPostgres(t *testing.T) {
	var includeEvent atomic.Bool
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/marketplace/messages/unread":
			if r.Method != http.MethodGet || r.URL.Query().Get("user_id") != "987654" ||
				r.URL.Query().Get("role") != "seller" || r.URL.Query().Get("tag") != "post_sale" {
				t.Error("wrong unread inventory scope or method")
			}
			_, _ = w.Write([]byte(`{"userId":987654,"results":[{"resource":"/packs/701"},{"resource":"/packs/700"}]}`))
		default:
			if !assertReadOnlyPackRequest(t, w, r, "700") {
				return
			}
			outgoing := syntheticPackMessage(oldPackMessageID, "MLB", "700", "987654", "12345")
			outgoing["message_date"] = map[string]string{"created": "2026-12-10T00:01:00Z"}
			msgs := []map[string]any{outgoing}
			if includeEvent.Load() {
				msgs = append(msgs, syntheticPackMessage(newPackMessageID, "MLB", "700", "12345", "987654"))
			}
			fakeMessagePage(w, 0, 30, len(msgs), msgs...)
		}
	})
	seedMessageOrder(t, c, "MLB", "700")
	c.service.cfg.AfterSalesConversationSyncEnabled = true
	job := c.job(messageTopic, newPackMessageID, "987654")
	if resource, err := c.prepare(t, job); !errors.Is(err, notifications.ErrMessageEventNotFound) || resource.Apply != nil {
		t.Fatalf("event without exact message was accepted: %v", err)
	}
	if got := c.count(t, "SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1", c.store); got != 0 {
		t.Fatalf("unmatched event inserted %d records", got)
	}
	includeEvent.Store(true)
	res, err := c.prepare(t, job)
	if err != nil || res.ResourceID != newPackMessageID || res.SellerID != "987654" {
		t.Fatalf("scoped worker did not prove notified resource: %+v %v", res, err)
	}
	if err := c.apply(t, res); err != nil {
		t.Fatal(err)
	}
	summary, err := c.service.OperationsSummary(t.Context(), c.owner)
	if err != nil || len(summary.Stores) != 1 || summary.Stores[0].PendingMessages == nil ||
		*summary.Stores[0].PendingMessages != 0 {
		t.Fatalf("observed newer seller reply must clear the operations pending count: %+v %v", summary, err)
	}
	res, err = c.prepare(t, job)
	if err != nil || len(c.calls()) != 5 || c.calls()[4].path != "/messages/packs/700/sellers/987654" {
		t.Fatalf("known resource failed to reuse local pack (or contacted legacy API): %v", err)
	}
	_, err = c.db.Exec(t.Context(), "UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1", c.store)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.apply(t, res); !errors.Is(err, notifications.ErrScope) {
		t.Fatalf("stale worker scope committed: %v", err)
	}
	if got := c.count(t, "SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1", c.store); got != 2 {
		t.Fatalf("worker should save the already-validated rows of the matched pack, got %d", got)
	}
}

func TestAfterSalesLongConversationEventAndHistoryAreIndependentPostgres(t *testing.T) {
	for _, tc := range []struct {
		name                                  string
		total, eventPosition, workerPackCalls int
	}{
		{"151_latest_at_offset_150", 151, 150, 2},
		{"301_latest_at_offset_0", 301, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var added atomic.Bool
			var duplicate atomic.Bool
			c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/marketplace/messages/unread" {
					if r.Method != http.MethodGet || r.URL.Query().Get("user_id") != "987654" {
						t.Error("unexpected unread inventory identity")
					}
					_, _ = w.Write([]byte(`{"userId":987654,"results":[{"resource":"/packs/700"}]}`))
					return
				}
				if !assertReadOnlyPackRequest(t, w, r, "700") {
					return
				}
				offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
				limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
				total := tc.total
				if added.Load() {
					total++
				}
				if limit < 1 || limit > 30 || offset < 0 || offset >= total {
					t.Error("unexpected page window")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var messages []map[string]any
				for index := offset; index < min(total, offset+limit); index++ {
					id := fmt.Sprintf("history%016d", index)
					if duplicate.Load() && index == 120 {
						id = fmt.Sprintf("history%016d", 1)
					}
					if index == tc.eventPosition {
						id = newPackMessageID
					}
					messages = append(messages, syntheticPackMessage(id, "MLB", "700", "12345", "987654"))
				}
				fakeMessagePage(w, offset, limit, total, messages...)
			})
			seedMessageOrder(t, c, "MLB", "700")
			c.service.cfg.AfterSalesConversationSyncEnabled = true
			c.service.cfg.AfterSalesPackRepliesEnabled = true
			ctx := t.Context()
			_, err := c.db.Exec(ctx, `INSERT INTO app.meli_customer_notifications
(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,created_at,checked_at)
VALUES($1,$2,$3,'987654','MLB','marketplace_messages','unreturnedoldrecord','700','available',now(),now())`,
				c.store, c.owner, c.parent)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				baselineCalls := len(c.calls())
				job := c.job(messageTopic, newPackMessageID, "987654")
				resource, err := c.prepare(t, job)
				if err != nil || resource.ResourceID != job.ResourceID {
					t.Fatalf("notified event failed independently of history: %v", err)
				}
				expected := tc.workerPackCalls
				if i == 0 {
					expected++
				} // Unread inventory only before the event has a known pack.
				if len(c.calls())-baselineCalls != expected {
					t.Fatalf("event needed full history or incorrect edge: %d", len(c.calls())-baselineCalls)
				}
				if err := c.apply(t, resource); err != nil {
					t.Fatal(err)
				}
			}
			rowCount := func() int {
				return c.count(t, "SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1", c.store)
			}
			if rowCount() != tc.workerPackCalls*packMessagePageSize+1 {
				t.Fatal("worker persisted beyond observed pages, removed the old row, or stored duplicates")
			}
			if got := c.count(t, "SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1 AND resource_id=$2",
				c.store, newPackMessageID); got != 1 {
				t.Fatalf("expected exactly one event row after replay, got %d", got)
			}
			refresh := func(cursor string) (AfterSalesRefreshResult, error) {
				return c.service.RefreshAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", cursor)
			}
			result, err := refresh("")
			if err != nil || !result.HistoryPartial || result.ReplyPreflightEligible || result.HistoryCursor == "" || rowCount() != 151 {
				t.Fatalf("bounded first history segment was not reported: partial=%t, rows=%d, %v", result.HistoryPartial, rowCount(), err)
			}
			foreignCalls := len(c.calls())
			if _, err = c.service.RefreshAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "701", result.HistoryCursor); !errors.Is(err, ErrInvalidAfterSalesFilter) || len(c.calls()) != foreignCalls {
				t.Fatalf("foreign pack reused history cursor: %v", err)
			}
			duplicate.Store(true)
			if _, err = refresh(result.HistoryCursor); !errors.Is(err, ErrAfterSalesHistoryChanged) || rowCount() != 151 {
				t.Fatal("cross-segment duplicate", err)
			}
			duplicate.Store(false)
			added.Store(true)
			if _, err = refresh(result.HistoryCursor); !errors.Is(err, ErrAfterSalesHistoryChanged) || rowCount() != 151 {
				t.Fatalf("changed provider total changed the cache: %v", err)
			}
			added.Store(false)
			for segment := 0; result.HistoryCursor != "" && segment < 3; segment++ {
				result, err = refresh(result.HistoryCursor)
				if err != nil {
					t.Fatal(err)
				}
			}
			if result.HistoryPartial || result.ReplyPreflightEligible || result.ReplyUnavailableReason != "history_too_long" || result.HistoryCursor != "" || rowCount() != tc.total+1 {
				t.Fatalf("resume lost prior local records or duplicated items: partial=%t rows=%d", result.HistoryPartial, rowCount())
			}
			if old := c.count(t, "SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1 AND resource_id='unreturnedoldrecord'", c.store); old != 1 {
				t.Fatal("past local record was removed")
			}
		})
	}
}

func TestAfterSalesNotificationDistinguishesMissingOrderAndPlatformPostgres(t *testing.T) {
	var unavailable atomic.Bool
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/marketplace/messages/unread" || r.Method != http.MethodGet {
			t.Error("unresolved job attempted unscoped pack read")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if unavailable.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"userId":987654,"results":[{"resource":"/packs/700"}]}`))
	})
	c.service.cfg.AfterSalesConversationSyncEnabled = true
	job := c.job(messageTopic, newPackMessageID, "987654")
	if res, err := c.prepare(t, job); !errors.Is(err, notifications.ErrMessageOrderUnresolved) || res.Apply != nil {
		t.Fatalf("missing order misclassified: %v", err)
	}
	unavailable.Store(true)
	if res, err := c.prepare(t, job); !errors.Is(err, notifications.ErrMessagePlatformRead) || res.Apply != nil {
		t.Fatalf("provider failure misclassified: %v", err)
	}
}

func TestAfterSalesFindsNoticeInsideExistingPageBudgetPostgres(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		total, pageSize, position int
		expectedOffsets           []int
	}{
		{"fourth_standard_page", 150, 30, 100, []int{0, 30, 60, 90}},
		{"provider_reduced_limit", 50, 10, 25, []int{0, 10, 20}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var offsetMu sync.Mutex
			var offsets []int
			c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/marketplace/messages/unread" {
					_, _ = w.Write([]byte(`{"userId":987654,"results":[{"resource":"/packs/700"}]}`))
					return
				}
				if !assertReadOnlyPackRequest(t, w, r, "700") {
					return
				}
				offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
				limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
				limit = min(tc.pageSize, limit)
				offsetMu.Lock()
				offsets = append(offsets, offset)
				offsetMu.Unlock()
				var messages []map[string]any
				for i := offset; i < min(tc.total, offset+limit); i++ {
					id := fmt.Sprintf("oldmessage%016d", i)
					if i == tc.position {
						id = newPackMessageID
					}
					messages = append(messages, syntheticPackMessage(id, "MLB", "700", "12345", "987654"))
				}
				fakeMessagePage(w, offset, limit, tc.total, messages...)
			})
			seedMessageOrder(t, c, "MLB", "700")
			c.service.cfg.AfterSalesConversationSyncEnabled = true
			job := c.job(messageTopic, newPackMessageID, "987654")
			res, err := c.prepare(t, job)
			if err != nil || res.ResourceID != job.ResourceID {
				t.Fatalf("did not find event within established budget: %v", err)
			}
			offsetMu.Lock()
			gotOffsets := append([]int(nil), offsets...)
			offsetMu.Unlock()
			if !slices.Equal(gotOffsets, tc.expectedOffsets) {
				t.Fatalf("did not scan by actual returned rows: got %v, want %v", gotOffsets, tc.expectedOffsets)
			}
			if n := c.count(t, "SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1", c.store); n != 0 {
				t.Fatalf("prepare wrote %d rows before worker commit", n)
			}
			if err = c.apply(t, res); err != nil {
				t.Fatal(err)
			}
			if n := c.count(t, "SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1 AND resource_id=$2",
				c.store, newPackMessageID); n != 1 {
				t.Fatalf("event was not stored once: %d", n)
			}
		})
	}
}

func TestPackMessageWithoutRecipient(t *testing.T) {
	auth := AuthorizedStore{SellerID: "1234", Verified: true, Markets: []Marketplace{{UserID: "987654", SiteID: "MLB"}, {UserID: "987655", SiteID: "MLM"}}}
	job := notifications.Job{Topic: messageTopic, NotificationUserID: "987654"}
	for from, want := range map[string]string{"987654": "outgoing", "12345": "incoming", "987655": "", "0": ""} {
		msg := syntheticPackMessage(newPackMessageID, "MLB", "700", from, "")
		delete(msg, "to")
		msg["message_resources"].([]map[string]string)[1]["name"] = "seller"
		raw, _ := json.Marshal(msg)
		got, err := decodeCustomerMessage(raw, newPackMessageID, job, auth, time.Now(), packScope{"MLB", "987654", "700"})
		if got.direction != want || (err == nil) != (want != "") {
			t.Errorf("from %s: %s %v", from, got.direction, err)
		}
	}
}

func TestAfterSalesReplyOnePageAndStatusPostgres(t *testing.T) {
	var upstream atomic.Int32
	var total atomic.Int32
	var shape atomic.Int32
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if !assertReadOnlyPackRequest(t, w, r, "700") {
			return
		}
		upstream.Add(1)
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		count := int(total.Load())
		rows := []map[string]any{}
		for i := offset; i < min(count, offset+limit); i++ {
			n := syntheticPackMessage(fmt.Sprintf("%016d", i+1), "MLB", "700", "12345", "987654")
			n["message_date"] = map[string]string{"created": time.Date(2026, 12, 10, 0, i, 0, 0, time.UTC).Format(time.RFC3339)}
			rows = append(rows, n)
		}
		doc := map[string]any{"paging": map[string]int{"limit": limit, "total": count, "offset": offset}, "messages": rows}
		switch shape.Load() {
		case 0:
			doc["conversation_status"] = map[string]string{"path": "/packs/700/sellers/987654", "status": "active"}
		case 1:
			doc["conversation_status"] = map[string]string{"path": "/packs/700/seller/987654", "status": "blocked"}
		case 2:
			doc["conversation_status"] = map[string]string{"path": "/packs/701/seller/987654", "status": "active"}
		case 4:
			doc["conversation_status"] = map[string]any{"path": "/packs/700/seller/987654", "status": 1}
		}
		_ = json.NewEncoder(w).Encode(doc)
	})
	ctx := t.Context()
	seedMessageOrder(t, c, "MLB", "700")
	c.service.cfg.AfterSalesConversationSyncEnabled = true
	c.service.cfg.AfterSalesPackRepliesEnabled = true
	refresh := func(cursor string) (AfterSalesRefreshResult, error) {
		return c.service.RefreshAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", cursor)
	}
	for _, tt := range []struct {
		total, shape int32
		eligible     bool
		reason       string
		err          error
	}{
		{29, 0, true, "", nil}, {30, 0, false, "history_too_long", ErrPackReplyTooLong},
		{31, 0, false, "history_too_long", ErrPackReplyTooLong},
		{29, 1, false, "conversation_blocked", ErrPackConversationBlocked},
		{29, 2, false, "conversation_unverified", ErrPackConversationUnverified},
		{29, 3, false, "conversation_unverified", ErrPackConversationUnverified},
		{29, 4, false, "conversation_unverified", ErrPackConversationUnverified},
	} {
		total.Store(tt.total)
		shape.Store(tt.shape)
		result, err := refresh("")
		if err != nil || result.HistoryPartial || result.ReplyPreflightEligible != tt.eligible || result.ReplyUnavailableReason != tt.reason {
			t.Fatalf("read must remain available with correct reply gate: %+v, %v for %+v", result, err, tt)
		}
		if tt.err != nil {
			page, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 50, "")
			if err != nil || len(page.Items) == 0 {
				t.Fatalf("no cached item: %v", err)
			}
			var item AfterSalesItem
			for _, row := range page.Items {
				if row.ResourceID == fmt.Sprintf("%016d", tt.total) {
					item = row
					break
				}
			}
			before := upstream.Load()
			err = c.service.ReplyAfterSales(ctx, c.owner, AfterSalesReply{
				AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", item.ResourceID},
				Kind:             "message", Text: "not sent", Confirmed: true, Checked: item.CheckedAt,
			})
			if !errors.Is(err, tt.err) || upstream.Load()-before != 1 {
				t.Fatalf("preflight must refuse after one GET: %v (GETs %d) for %+v", err, upstream.Load()-before, tt)
			}
		}
	}
	scope := packScope{"MLB", "987654", "700"}
	sealed, err := c.service.cipher.Seal("1\n2\n3", packHistoryAAD(c.owner, c.store, scope))
	if err != nil {
		t.Fatal(err)
	}
	before := upstream.Load()
	if _, err = refresh(base64.RawURLEncoding.EncodeToString(sealed)); !errors.Is(err, ErrAfterSalesCursorExpired) || upstream.Load() != before {
		t.Fatalf("an old authenticated cursor should request a reset before I/O: %v", err)
	}
}
