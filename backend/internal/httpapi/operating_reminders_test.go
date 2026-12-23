package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
