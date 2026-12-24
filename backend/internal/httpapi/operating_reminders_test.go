package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestOperatingReminderDefaultsAndInput(t *testing.T) {
	v := defaultReminderSettings()
	if !v.valid() || v.Enabled || v.Question.Enabled || v.Message.Enabled || v.Claim.Enabled || v.Dispatch.Enabled || v.Procurement.Enabled || v.Urgent || v.DailyMinute != 540 {
		t.Fatalf("unsafe defaults: %+v", v)
	}
	if reminderSendKey.MatchString("SCTa/../../secret") || reminderSendKey.MatchString("https://example.org/") {
		t.Fatal("nonofficial destination accepted")
	}
}

func TestOperatingReminderOwnerQuotaAndEvidencePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("missing disposable PostgreSQL")
		}
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	store, e := collections.Open(ctx, dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer store.DB.Close()
	if e = migrations.Apply(ctx, store.DB); e != nil {
		t.Fatal(e)
	}
	owner := "61760000-0000-4000-8000-000000000075"
	other := "61760000-0000-4000-8000-000000000076"
	id := "61760000-0000-4000-8000-000000000077"
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	cleanup := func() {
		_, _ = store.DB.Exec(context.Background(), `DELETE FROM app.meli_store_connections WHERE id=$1`, id)
		_, _ = store.DB.Exec(context.Background(), `DELETE FROM app.users WHERE id IN ($1,$2)`, owner, other)
	}
	cleanup()
	defer cleanup()
	_, e = store.DB.Exec(ctx, `INSERT INTO app.users(id) VALUES($1),($2)`, owner, other)
	must(e)
	_, e = store.DB.Exec(ctx, `INSERT INTO app.meli_store_connections(id,owner_user_id,seller_id,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
 VALUES($1,$2,'617600000001',decode('01','hex'),decode('02','hex'),now()+interval '1 hour','[{"site_id":"MLM","user_id":"617600000002","logistic_type":"remote"}]','verified')`, id, owner)
	must(e)
	service, e := NewAccountServices(store.DB, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{19}, 32)), "v1")
	must(e)
	must(service.ConfigureOperatingReminders(ctx))
	secret := "SCTsynthetic0000000000000000"
	v := defaultReminderSettings()
	v.Enabled = true
	v.Stores = []string{id}
	v.DailyMinute = 0
	v.Question.Enabled = true
	v.Procurement.Enabled = true
	if !errors.Is(service.saveReminder(ctx, other, reminderInput{v, &secret}), errReminderInvalid) {
		t.Fatal("cross-owner store selected")
	}
	must(service.saveReminder(ctx, owner, reminderInput{v, &secret}))
	var cipher []byte
	must(store.DB.QueryRow(ctx, `SELECT encrypted_send_key FROM app.operating_reminder_settings WHERE owner_user_id=$1`, owner).Scan(&cipher))
	if bytes.Contains(cipher, []byte(secret)) {
		t.Fatal("plaintext stored")
	}
	if _, e = service.decrypt(other, "operating-reminder", cipher); e == nil {
		t.Fatal("ciphertext moved between owners")
	}
	handler := HandlerWithAccountServices(store, stubVerifier{id: owner}, nil, nil, nil, nil, service)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/account/operating-reminders", nil)
	req.Header.Set("Authorization", "Bearer synthetic-session")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != 200 || strings.Contains(res.Body.String(), secret) || !strings.Contains(res.Body.String(), `"key_configured":true`) {
		t.Fatalf("invalid response status: %d", res.Code)
	}
	calls := 0
	sender := func(_ context.Context, k, title string) string {
		calls++
		if k != secret || strings.Contains(title, "617600") || strings.Contains(title, "private") {
			t.Fatal("credential or business identity leaked to title")
		}
		return "unknown"
	}
	add := func(q, status string) {
		_, e = store.DB.Exec(ctx, `INSERT INTO app.meli_customer_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,status,body,created_at,checked_at)
 VALUES($1,$2,'617600000001','617600000002','MLM','marketplace_questions',$3,$4,'private',now()-interval '25 hours',now())`, id, owner, q, status)
		must(e)
	}
	add("101", "ANSWERED")
	state, e := service.dispatchReminder(ctx, owner, false, sender)
	must(e)
	if state != "" || calls != 0 {
		t.Fatal("resolved item or no procurement link caused push")
	}
	_, e = store.DB.Exec(ctx, `UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1`, id)
	must(e)
	add("102", "UNANSWERED")
	state, e = service.dispatchReminder(ctx, owner, false, sender)
	must(e)
	if state != "" || calls != 0 {
		t.Fatal("paused store pushed")
	}
	_, e = store.DB.Exec(ctx, `UPDATE app.meli_store_connections SET operations_enabled=true WHERE id=$1`, id)
	must(e)
	// First empty daily scan is durably throttled, not counted as a send.
	state, e = service.dispatchReminder(ctx, owner, false, sender)
	must(e)
	if state != "" || calls != 0 {
		t.Fatal("empty daily throttle not applied")
	}
	_, e = store.DB.Exec(ctx, `UPDATE app.operating_reminder_settings SET wechat_daily_scan_at=now()-interval '31 minutes' WHERE owner_user_id=$1`, owner)
	must(e)
	state, e = service.dispatchReminder(ctx, owner, false, sender)
	must(e)
	if state != "unknown" || calls != 1 {
		t.Fatal("expected one unresolved push")
	}
	_, e = service.dispatchReminder(ctx, owner, false, sender)
	must(e)
	if calls != 1 {
		t.Fatal("unknown result replayed")
	}
	// Concurrent processes share a persistent reservation; the first explicit
	// test consumes one slot and its unknown result blocks further tests.
	state, e = service.dispatchReminder(ctx, owner, true, sender)
	must(e)
	if state != "unknown" || calls != 2 {
		t.Fatal("test not sent")
	}
	if _, e = service.dispatchReminder(ctx, owner, true, sender); !errors.Is(e, errReminderQuota) || calls != 2 {
		t.Fatal("unknown test replayed")
	}
	var n int
	must(store.DB.QueryRow(ctx, `SELECT count(*) FROM app.operating_reminder_sends WHERE owner_user_id=$1`, owner).Scan(&n))
	if n != 2 {
		t.Fatalf("reservations=%d", n)
	}
	// Exhaust allowance with synthetic historical reservations; count the failed
	// and unresolved results rather than only accepted notifications.
	_, e = store.DB.Exec(ctx, `INSERT INTO app.operating_reminder_sends(owner_user_id,day,kind,state) SELECT $1,(now() AT TIME ZONE 'Asia/Shanghai')::date,'urgent','rejected' FROM generate_series(1,3)`, owner)
	must(e)
	if _, e = service.dispatchReminder(ctx, owner, false, sender); !errors.Is(e, errReminderQuota) {
		t.Fatal("quota not enforced")
	}
	reset := func() {
		_, e := store.DB.Exec(ctx, `DELETE FROM app.operating_reminder_sends WHERE owner_user_id=$1`, owner)
		must(e)
		_, e = store.DB.Exec(ctx, `DELETE FROM app.operating_reminder_items WHERE owner_user_id=$1`, owner)
		must(e)
		_, e = store.DB.Exec(ctx, `UPDATE app.operating_reminder_settings SET wechat_daily_scan_at=NULL WHERE owner_user_id=$1`, owner)
		must(e)
	}
	before := calls
	for _, which := range []string{"paused", "disabled", "key_removed", "answered", "day_changed"} {
		t.Run(which, func(t *testing.T) {
			reset()
			must(service.saveReminder(ctx, owner, reminderInput{v, &secret}))
			_, e := store.DB.Exec(ctx, `UPDATE app.meli_store_connections SET operations_enabled=true WHERE id=$1`, id)
			must(e)
			_, e = store.DB.Exec(ctx, `UPDATE app.meli_customer_notifications SET status='UNANSWERED' WHERE store_id=$1 AND resource_id='102'`, id)
			must(e)
			d, e := service.reserveReminder(ctx, owner, false)
			must(e)
			if d.id == "" {
				t.Fatal("reservation absent")
			}
			switch which {
			case "paused":
				_, e = store.DB.Exec(ctx, `UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1`, id)
				must(e)
			case "disabled":
				disabled := v
				disabled.Enabled = false
				must(service.saveReminder(ctx, owner, reminderInput{disabled, nil}))
			case "key_removed":
				empty := ""
				must(service.saveReminder(ctx, owner, reminderInput{v, &empty}))
			case "answered":
				_, e = store.DB.Exec(ctx, `UPDATE app.meli_customer_notifications SET status='ANSWERED' WHERE store_id=$1 AND resource_id='102'`, id)
				must(e)
			case "day_changed":
				d.day = "2000-01-01"
			}
			st, e := service.dispatchReservedReminder(ctx, owner, d, sender)
			must(e)
			if st != "not_dispatched" || calls != before {
				t.Fatalf("permission mutation sent: %s / %d", st, calls)
			}
		})
	}
	// Last mutation was a day cancellation; no item consumed. Same-day retry,
	// then a separate cancelled test reservation must both be allowed.
	var consumed int
	must(store.DB.QueryRow(ctx, `SELECT count(*) FROM app.operating_reminder_items WHERE owner_user_id=$1`, owner).Scan(&consumed))
	if consumed != 0 {
		t.Fatal("cancelled daily consumed item")
	}
	must(service.saveReminder(ctx, owner, reminderInput{v, &secret}))
	d, e := service.reserveChannel(ctx, owner, "wechat", false)
	must(e)
	if d.id == "" {
		t.Fatal("cancelled daily blocked new reservation")
	}
	st, e := service.dispatchReservedReminder(ctx, owner, d, func(_ context.Context, _ string, title string) string {
		if !strings.Contains(title, "1项") {
			t.Fatal("wrong actual dedup title")
		}
		return "accepted"
	})
	must(e)
	if st != "accepted" {
		t.Fatal("retry daily not accepted")
	}
	d, e = service.reserveChannel(ctx, owner, "wechat", true)
	must(e)
	must(service.saveReminderChannel(ctx, owner, "wechat", reminderChannelInput{Enabled: false}))
	st, e = service.dispatchReservedReminder(ctx, owner, d, func(context.Context, string, string) string { t.Fatal("cancelled test sent"); return "unknown" })
	must(e)
	if st != "not_dispatched" {
		t.Fatal("test cancel missing")
	}
	must(service.saveReminderChannel(ctx, owner, "wechat", reminderChannelInput{Enabled: true}))
	d, e = service.reserveChannel(ctx, owner, "wechat", true)
	must(e)
	if d.id == "" {
		t.Fatal("cancelled test blocked retry")
	}
	// Explicitly age an unpermitted test reservation. Its old permit must fail.
	_, e = store.DB.Exec(ctx, `UPDATE app.operating_reminder_sends SET created_at=now()-interval '31 seconds' WHERE id=$1`, d.id)
	must(e)
	newD, e := service.reserveChannel(ctx, owner, "wechat", true)
	must(e)
	if newD.id == "" {
		t.Fatal("stale pre-permit reservation not reclaimed")
	}
	st, e = service.dispatchReservedReminder(ctx, owner, d, func(context.Context, string, string) string { t.Fatal("expired permit sent"); return "unknown" })
	must(e)
	if st != "not_dispatched" {
		t.Fatal("expired permit did not cancel")
	}
	reset()
	must(service.saveReminder(ctx, owner, reminderInput{v, &secret}))
	var parallel atomic.Int64
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := service.dispatchReminder(ctx, owner, false, func(context.Context, string, string) string { parallel.Add(1); return "accepted" })
			if e != nil && !errors.Is(e, errReminderQuota) {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if parallel.Load() != 1 {
		t.Fatalf("concurrent daily dispatch=%d", parallel.Load())
	}
	// Real cache branches: unread hints alone cannot establish pending reply.
	v.Message.Enabled = true
	v.Claim.Enabled = true
	v.Dispatch.Enabled = true
	countFacts := func(kind string) int {
		tx, e := store.DB.Begin(ctx)
		must(e)
		defer tx.Rollback(ctx)
		facts, _, e := reminderFacts(ctx, tx, owner, v, "daily", time.Now())
		must(e)
		n := 0
		for _, x := range facts {
			if x.kind == kind {
				n++
			}
		}
		return n
	}
	_, e = store.DB.Exec(ctx, `INSERT INTO app.meli_after_sales_unread_hints(store_id,owner_user_id,parent_seller_id,site_id,seller_id,pack_id,unread_count,observed_at) VALUES($1,$2,'617600000001','MLM','617600000002','201',1,now()-interval '1 hour')`, id, owner)
	must(e)
	if countFacts("message") != 0 {
		t.Fatal("unread hint treated as unanswered")
	}
	_, e = store.DB.Exec(ctx, `INSERT INTO app.meli_customer_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,direction,created_at,checked_at) VALUES($1,$2,'617600000001','617600000002','MLM','marketplace_messages','syntheticmessage001','201','available','incoming',now()-interval '25 hours',now())`, id, owner)
	must(e)
	if countFacts("message") != 0 {
		t.Fatal("incomplete cached message treated as pending")
	}
	_, e = store.DB.Exec(ctx, `UPDATE app.meli_after_sales_unread_hints h SET handled_at=(SELECT checked_at FROM app.meli_customer_notifications x WHERE x.store_id=h.store_id AND x.resource_id='syntheticmessage001') WHERE h.store_id=$1`, id)
	must(e)
	if countFacts("message") != 1 {
		t.Fatal("complete pending cached conversation not counted")
	}
	_, e = store.DB.Exec(ctx, `INSERT INTO app.meli_customer_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,direction,created_at,checked_at) VALUES($1,$2,'617600000001','617600000002','MLM','marketplace_messages','syntheticmessage002','201','available','outgoing',now()-interval '23 hours',now())`, id, owner)
	must(e)
	if countFacts("message") != 0 {
		t.Fatal("replied conversation counted")
	}
	_, e = store.DB.Exec(ctx, `INSERT INTO app.meli_claim_notifications(store_id,owner_user_id,parent_seller_id,seller_id,site_id,claim_id,resource_type,related_id,status,stage,claim_type,reason_code,due_at,last_updated,checked_at,seller_mandatory,claim_evidence,claim_evidence_checked_at)
 SELECT $1,$2,'617600000001','617600000002','MLM',x.id,'order','101',x.status,'claim','mediations','',CASE WHEN x.known THEN now()+interval '2 hours' END,now()-interval '1 hour',now(),x.known,CASE WHEN x.known THEN 'verified' ELSE 'unknown' END,CASE WHEN x.known THEN now() END
 FROM (VALUES ('301','opened',true),('302','closed',true),('303','opened',false)) x(id,status,known)`, id, owner)
	must(e)
	if countFacts("claim") != 1 {
		t.Fatal("claim deadline/closed/unknown evidence mismatch")
	}
	_, e = store.DB.Exec(ctx, `INSERT INTO app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,shipment_id,shipment_snapshot)
 SELECT $1,'MLM','remote','617600000002',x.id,'paid','USD',1,now()-interval '25 hours',now(),x.ship,jsonb_build_object('shipment_id',x.ship,'status',x.status) FROM (VALUES ('401','501','ready_to_ship'),('402','502','delivered'),('403','503','ready_to_ship'),('404','504','ready_to_ship')) x(id,ship,status)`, id)
	must(e)
	_, e = store.DB.Exec(ctx, `INSERT INTO app.meli_order_dispatch_sla(store_id,site_id,logistic_type,seller_id,order_id,shipment_id,sla_status,expected_date,checked_at)
 SELECT store_id,site_id,logistic_type,seller_id,order_id,CASE WHEN order_id='404' THEN '505' ELSE shipment_id END,'on_time',now()+interval '1 hour',CASE WHEN order_id='403' THEN now()-interval '49 hours' ELSE now() END FROM app.meli_orders WHERE store_id=$1`, id)
	must(e)
	if countFacts("dispatch") != 1 {
		t.Fatal("dispatch current/delivered/stale/mismatched shipment evidence mismatch")
	}
	// Each group channel has separate quota/unknown state and exact final permission.
	fw := "https://open.feishu.cn/open-apis/bot/v2/hook/12345678-1234-1234-1234-123456789012"
	ww := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=12345678-1234-1234-1234-123456789012"
	sig := "synthetic-sign"
	must(service.saveReminderChannel(ctx, owner, "feishu", reminderChannelInput{Enabled: true, Webhook: &fw, Secret: &sig}))
	must(service.saveReminderChannel(ctx, owner, "wecom", reminderChannelInput{Enabled: true, Webhook: &ww}))
	var enc []byte
	must(store.DB.QueryRow(ctx, `SELECT feishu_ciphertext FROM app.operating_reminder_settings WHERE owner_user_id=$1`, owner).Scan(&enc))
	if _, e = service.decrypt(other, reminderChannelAAD("feishu"), enc); e == nil {
		t.Fatal("cross-owner credential")
	}
	if _, e = service.decrypt(owner, reminderChannelAAD("wecom"), enc); e == nil {
		t.Fatal("cross-channel credential")
	}
	for _, channel := range []string{"feishu", "wecom"} {
		view, e := service.reminderChannelView(ctx, owner, channel)
		must(e)
		raw, _ := json.Marshal(view)
		if !view.Configured || bytes.Contains(raw, []byte("12345678")) || bytes.Contains(raw, []byte(sig)) {
			t.Fatal("credential view leak")
		}
		d, e := service.reserveChannel(ctx, owner, channel, true)
		must(e)
		if d.id == "" {
			t.Fatal("channel independent reservation missing")
		}
		state, e := service.dispatchReservedReminder(ctx, owner, d, func(context.Context, string, string) string { return "unknown" })
		must(e)
		if state != "unknown" {
			t.Fatal("channel did not dispatch")
		}
		if _, e = service.reserveChannel(ctx, owner, channel, true); !errors.Is(e, errReminderQuota) {
			t.Fatal("channel unknown replay")
		}
	}
	// The prior WeChat daily reservation does not consume the same business item
	// on another selected channel; the channel-specific daily and item keys do.
	for _, channel := range []string{"feishu", "wecom"} {
		d, e := service.reserveChannel(ctx, owner, channel, false)
		must(e)
		if d.id == "" {
			t.Fatal("daily dedup crossed channels")
		}
		st, e := service.dispatchReservedReminder(ctx, owner, d, func(context.Context, string, string) string { return "accepted" })
		must(e)
		if st != "accepted" {
			t.Fatal("daily permit failed")
		}
		if d, e := service.reserveChannel(ctx, owner, channel, false); e != nil || d.id != "" {
			t.Fatal("daily replay")
		}
	}
	// A binding disabled after reserve invalidates its permission independently.
	_, e = store.DB.Exec(ctx, `DELETE FROM app.operating_reminder_sends WHERE owner_user_id=$1 AND channel='feishu' AND kind='test'`, owner)
	must(e)
	d, e = service.reserveChannel(ctx, owner, "feishu", true)
	must(e)
	if d.id == "" {
		t.Fatal("test reservation missing")
	}
	must(service.saveReminderChannel(ctx, owner, "feishu", reminderChannelInput{Enabled: false}))
	dispatched, e := service.dispatchReservedReminder(ctx, owner, d, func(context.Context, string, string) string { t.Fatal("disabled channel sent"); return "unknown" })
	must(e)
	if dispatched != "not_dispatched" {
		t.Fatal("disable did not fence")
	}
	// Explicit channel off survives legacy public-rule/save-key API.
	must(service.saveReminderChannel(ctx, owner, "wechat", reminderChannelInput{Enabled: false}))
	must(service.saveReminder(ctx, owner, reminderInput{v, &secret}))
	ch, e := service.reminderChannelView(ctx, owner, "wechat")
	must(e)
	if ch.Enabled {
		t.Fatal("legacy replacement re-enabled explicit channel off")
	}
	emptyKey := ""
	must(service.saveReminderChannel(ctx, owner, "wecom", reminderChannelInput{Enabled: true, Webhook: &emptyKey}))
	var keyID string
	var enabled bool
	must(store.DB.QueryRow(ctx, `SELECT wecom_key_id,wecom_enabled FROM app.operating_reminder_settings WHERE owner_user_id=$1`, owner).Scan(&keyID, &enabled))
	if keyID != "" || enabled {
		t.Fatal("robot removal left key ID or enabled")
	}
	empty := ""
	must(service.saveReminder(ctx, owner, reminderInput{v, &empty}))
	view, e := service.reminderView(ctx, owner)
	must(e)
	if view.KeyConfigured {
		t.Fatal("key remained configured")
	}
	raw, e := json.Marshal(view)
	must(e)
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatal("view leaked key")
	}
}

type reminderRoundTripper func(*http.Request) (*http.Response, error)

func (f reminderRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestOperatingReminderServerChanContract(t *testing.T) {
	for _, c := range []struct {
		body, want string
		status     int
	}{{`{"code":0}`, "accepted", 200}, {`{"code":1}`, "rejected", 200}, {`{"code":"0"}`, "unknown", 200}, {`{}`, "unknown", 200}, {`{}`, "unknown", 302}} {
		calls := 0
		state := sendServerChanTransport(context.Background(), "SCTsynthetic0000000000000000", "经营提醒", reminderRoundTripper(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "POST" || r.URL.Scheme != "https" || r.URL.Host != "sctapi.ftqq.com" || r.URL.Path != "/SCTsynthetic0000000000000000.send" {
				t.Fatal("unexpected endpoint")
			}
			if err := r.ParseForm(); err != nil || r.Form.Get("channel") != "9" || r.Form.Get("title") != "经营提醒" {
				t.Fatal("form encoding mismatch")
			}
			return &http.Response{StatusCode: c.status, Header: http.Header{"Location": {"https://example.invalid/"}}, Body: io.NopCloser(strings.NewReader(c.body))}, nil
		}))
		if state != c.want || calls != 1 {
			t.Fatalf("wire result=%s calls=%d want=%s", state, calls, c.want)
		}
	}
}
