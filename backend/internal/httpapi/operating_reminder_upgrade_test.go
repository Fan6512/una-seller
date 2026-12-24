package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Apply the actual historical 0055 SQL, populate it, then run the production
// migration entry point twice. Dedicated disposable DB: never drop or alter the
// shared test database or use a production DSN.
func TestOperatingReminderPopulated0055UpgradePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("missing TEST_DATABASE_URL")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	cfg, e := pgxpool.ParseConfig(dsn)
	must(e)
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatal("requires a disposable _test database")
	}
	admin, e := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	must(e)
	defer admin.Close(ctx)
	name := fmt.Sprintf("reminder_0055_%d_test", time.Now().UnixNano())
	ident := pgx.Identifier{name}.Sanitize()
	_, e = admin.Exec(ctx, "CREATE DATABASE "+ident)
	must(e)
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, e := admin.Exec(cleanup, "DROP DATABASE "+ident); e != nil {
			t.Error(e)
		}
	}()
	cfg.ConnConfig.Database = name
	db, e := pgxpool.NewWithConfig(ctx, cfg)
	must(e)
	defer db.Close()
	conn, e := db.Acquire(ctx)
	must(e)
	for _, file := range []string{"0001_source_collections.sql", "0055_operating_reminders.sql"} {
		raw, e := os.ReadFile("../../migrations/" + file)
		if e != nil {
			conn.Release()
			t.Fatal(e)
		}
		if _, e = conn.Conn().PgConn().Exec(ctx, string(raw)).ReadAll(); e != nil {
			conn.Release()
			t.Fatal(e)
		}
	}
	conn.Release()
	var absent bool
	must(db.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema='app' AND table_name='operating_reminder_sends' AND column_name='channel')`).Scan(&absent))
	if !absent {
		t.Fatal("fixture never reached historical schema")
	}
	owner := "61995500-0000-4000-8000-000000000001"
	fresh := "61995500-0000-4000-8000-000000000002"
	service, e := NewAccountServices(db, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{23}, 32)), "v1")
	must(e)
	secret := "SCTsyntheticold000000000000000"
	sealed, e := service.encrypt(owner, "operating-reminder", []byte(secret))
	must(e)
	v := defaultReminderSettings()
	v.Enabled = true
	v.DailyMinute = 1
	v.Question.Enabled = true
	settings, e := json.Marshal(v)
	must(e)
	_, e = db.Exec(ctx, `INSERT INTO app.users(id) VALUES($1),($2)`, owner, fresh)
	must(e)
	_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_settings(owner_user_id,settings,encrypted_send_key,key_id) VALUES($1,$2::jsonb,$3,'v1')`, owner, settings, sealed)
	must(e)
	day := time.Now().In(reminderZone).Format("2006-01-02")
	_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_sends(owner_user_id,day,kind,state,permitted_at,cancelled_at)
 SELECT $1,$2::date,x.kind,x.state,CASE WHEN x.cancelled THEN NULL ELSE now() END,CASE WHEN x.cancelled THEN now() END
 FROM (VALUES ('daily','accepted',false),('test','unknown',false),('urgent','rejected',false),('urgent','unknown',true),('test','accepted',false),('urgent','unknown',false)) x(kind,state,cancelled)`, owner, day)
	must(e)
	itemHash := strings.Repeat("a", 64)
	_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_items(owner_user_id,day,item_hash) VALUES($1,$2::date,$3)`, owner, day, itemHash)
	must(e)
	snapshot := func(after bool) [][2]string {
		fields := []struct{ table, excluded, order string }{{"settings", "wechat_enabled' - 'feishu_enabled' - 'feishu_ciphertext' - 'feishu_key_id' - 'wecom_enabled' - 'wecom_ciphertext' - 'wecom_key_id' - 'wechat_daily_scan_at' - 'feishu_daily_scan_at' - 'wecom_daily_scan_at", "owner_user_id"}, {"sends", "channel' - 'reservation_v2", "id"}, {"items", "channel", "item_hash"}}
		out := [][2]string{}
		for _, f := range fields {
			expr := "to_jsonb(t)"
			if after {
				expr += " - '" + f.excluded + "'"
			}
			var value string
			must(db.QueryRow(ctx, "SELECT COALESCE(jsonb_agg("+expr+" ORDER BY "+f.order+"),'[]'::jsonb)::text FROM app.operating_reminder_"+f.table+" t WHERE owner_user_id=$1::uuid", owner).Scan(&value))
			out = append(out, [2]string{f.table, value})
		}
		return out
	}
	before := snapshot(false)
	for i := 0; i < 2; i++ {
		must(migrations.Apply(ctx, db))
		got := snapshot(true)
		for j := range got {
			if got[j] != before[j] {
				t.Fatalf("0056 apply %d changed historical %s", i+1, got[j][0])
			}
		}
		var correct bool
		must(db.QueryRow(ctx, `SELECT wechat_enabled AND NOT feishu_enabled AND NOT wecom_enabled AND feishu_ciphertext IS NULL AND wecom_ciphertext IS NULL FROM app.operating_reminder_settings WHERE owner_user_id=$1`, owner).Scan(&correct))
		if !correct {
			t.Fatal("legacy channel defaults changed")
		}
		var count int
		must(db.QueryRow(ctx, `SELECT count(*) FROM app.operating_reminder_sends WHERE owner_user_id=$1 AND channel='wechat' AND day=$2::date AND cancelled_at IS NULL`, owner, day).Scan(&count))
		if count != 5 {
			t.Fatal("legacy quota changed")
		}
		must(db.QueryRow(ctx, `SELECT count(*) FROM app.operating_reminder_items WHERE owner_user_id=$1 AND channel='wechat' AND item_hash=$2`, owner, itemHash).Scan(&count))
		if count != 1 {
			t.Fatal("legacy dedup changed")
		}
	}
	must(service.ConfigureOperatingReminders(ctx))
	var current []byte
	must(db.QueryRow(ctx, `SELECT encrypted_send_key FROM app.operating_reminder_settings WHERE owner_user_id=$1`, owner).Scan(&current))
	plain, e := service.decrypt(owner, reminderChannelAAD("wechat"), current)
	must(e)
	if string(plain) != secret || !bytes.Equal(current, sealed) {
		t.Fatal("legacy AAD or ciphertext changed")
	}
	if _, e = service.reserveChannel(ctx, owner, "wechat", true); !errors.Is(e, errReminderQuota) {
		t.Fatal("legacy unknown or quota reopened")
	}
	if _, e = service.reserveChannel(ctx, owner, "wechat", false); !errors.Is(e, errReminderQuota) {
		t.Fatal("legacy daily quota reopened")
	}
	_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_settings(owner_user_id,settings) VALUES($1,$2::jsonb)`, fresh, settings)
	must(e)
	var allOff bool
	must(db.QueryRow(ctx, `SELECT NOT wechat_enabled AND NOT feishu_enabled AND NOT wecom_enabled FROM app.operating_reminder_settings WHERE owner_user_id=$1`, fresh).Scan(&allOff))
	if !allOff {
		t.Fatal("new account channels not default off")
	}
	duplicate := func(e error) {
		t.Helper()
		var pgErr *pgconn.PgError
		if !errors.As(e, &pgErr) || pgErr.Code != "23505" {
			t.Fatalf("expected unique rejection: %v", e)
		}
	}
	_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_sends(owner_user_id,day,kind,channel) VALUES($1,$2::date,'daily','wechat')`, owner, day)
	duplicate(e)
	_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_items(owner_user_id,day,item_hash,channel) VALUES($1,$2::date,$3,'wechat')`, owner, day, itemHash)
	duplicate(e)
	for _, c := range []struct{ channel, webhook string }{
		{"feishu", "https://open.feishu.cn/open-apis/bot/v2/hook/12345678-1234-1234-1234-123456789012"},
		{"wecom", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=12345678-1234-1234-1234-123456789012"},
	} {
		must(service.saveReminderChannel(ctx, owner, c.channel, reminderChannelInput{Enabled: true, Webhook: &c.webhook}))
		d, e := service.reserveChannel(ctx, owner, c.channel, true)
		must(e)
		if d.id == "" {
			t.Fatal("legacy quota crossed robot channel")
		}
		st, e := service.dispatchReservedReminder(ctx, owner, d, func(context.Context, string, string) string { return "unknown" })
		must(e)
		if st != "unknown" {
			t.Fatal("robot test outcome missing")
		}
		if _, e = service.reserveChannel(ctx, owner, c.channel, true); !errors.Is(e, errReminderQuota) {
			t.Fatal("robot unknown replay")
		}
		_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_sends(owner_user_id,day,kind,channel) VALUES($1,$2::date,'daily',$3)`, owner, day, c.channel)
		must(e)
		_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_sends(owner_user_id,day,kind,channel) VALUES($1,$2::date,'daily',$3)`, owner, day, c.channel)
		duplicate(e)
		_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_items(owner_user_id,day,item_hash,channel) VALUES($1,$2::date,$3,$4)`, owner, day, itemHash, c.channel)
		must(e)
		_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_items(owner_user_id,day,item_hash,channel) VALUES($1,$2::date,$3,$4)`, owner, day, itemHash, c.channel)
		duplicate(e)
	}
	for _, id := range []string{"61995500-0000-4000-8000-000000000003", "61995500-0000-4000-8000-000000000004"} {
		_, e = db.Exec(ctx, `INSERT INTO app.users(id) VALUES($1)`, id)
		must(e)
		_, e = db.Exec(ctx, `INSERT INTO app.operating_reminder_settings(owner_user_id,settings,encrypted_send_key,key_id) VALUES($1,$2::jsonb,$3,'v1')`, id, settings, sealed)
		must(e)
	}
	page, next, e := service.reminderOwnerPage(ctx, "", 2)
	must(e)
	if len(page) != 2 || next != page[1] {
		t.Fatal("rotation first page")
	}
	tail, wrap, e := service.reminderOwnerPage(ctx, next, 2)
	must(e)
	if len(tail) != 1 || wrap != "" || tail[0] == page[0] || tail[0] == page[1] {
		t.Fatal("rotation tail")
	}
	again, _, e := service.reminderOwnerPage(ctx, wrap, 2)
	must(e)
	if len(again) != 2 || again[0] != page[0] {
		t.Fatal("rotation did not wrap")
	}

}
