package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/jackc/pgx/v5"
)

type reminderRule struct {
	Enabled bool `json:"enabled"`
	Hours   int  `json:"hours"`
}
type reminderSettings struct {
	Enabled            bool         `json:"enabled"`
	Stores             []string     `json:"stores"`
	DailyMinute        int          `json:"daily_minute"`
	Urgent             bool         `json:"urgent"`
	Question           reminderRule `json:"question"`
	Message            reminderRule `json:"message"`
	Claim              reminderRule `json:"claim"`
	ClaimDeadlineHours int          `json:"claim_deadline_hours"`
	Procurement        reminderRule `json:"procurement"`
	Dispatch           reminderRule `json:"dispatch"`
}
type reminderView struct {
	reminderSettings
	Available     bool   `json:"available"`
	KeyConfigured bool   `json:"key_configured"`
	NeedsRebind   bool   `json:"needs_rebind"`
	LastState     string `json:"last_state"`
}
type reminderInput struct {
	reminderSettings
	SendKey *string `json:"send_key"` // omitted preserves; explicit empty removes
}

var reminderUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var reminderSendKey = regexp.MustCompile(`^SCT[A-Za-z0-9]{12,128}$`)
var reminderZone = time.FixedZone("Beijing", 8*3600)
var errReminderUnavailable = errors.New("reminder unavailable")
var errReminderQuota = errors.New("reminder daily quota")
var errReminderInvalid = errors.New("invalid reminder settings")

func defaultReminderSettings() reminderSettings {
	return reminderSettings{Stores: []string{}, DailyMinute: 540, Question: reminderRule{Hours: 24}, Message: reminderRule{Hours: 24}, Claim: reminderRule{Hours: 24}, ClaimDeadlineHours: 6, Procurement: reminderRule{Hours: 24}, Dispatch: reminderRule{Hours: 6}}
}
func (v reminderSettings) valid() bool {
	if len(v.Stores) > 100 || v.DailyMinute < 0 || v.DailyMinute > 1439 || v.ClaimDeadlineHours < 1 || v.ClaimDeadlineHours > 168 {
		return false
	}
	seen := map[string]bool{}
	for _, id := range v.Stores {
		if !reminderUUID.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	for _, r := range []reminderRule{v.Question, v.Message, v.Claim, v.Procurement, v.Dispatch} {
		if r.Hours < 1 || r.Hours > 168 {
			return false
		}
	}
	return true
}
func (s *AccountServices) ConfigureOperatingReminders(ctx context.Context) error {
	// Isolated optional module preflight: permissions, schema and RLS must be usable.
	var ready bool
	err := s.db.QueryRow(ctx, `SELECT
 (SELECT count(*)=3 FROM pg_class WHERE oid IN ('app.operating_reminder_settings'::regclass,'app.operating_reminder_sends'::regclass,'app.operating_reminder_items'::regclass) AND relrowsecurity)
 AND NOT EXISTS(SELECT 1 FROM pg_class WHERE oid IN ('app.operating_reminder_settings'::regclass,'app.operating_reminder_sends'::regclass,'app.operating_reminder_items'::regclass) AND row_security_active(oid))
 AND has_table_privilege(current_user,'app.operating_reminder_settings','SELECT') AND has_table_privilege(current_user,'app.operating_reminder_settings','INSERT') AND has_table_privilege(current_user,'app.operating_reminder_settings','UPDATE')
 AND has_table_privilege(current_user,'app.operating_reminder_sends','SELECT') AND has_table_privilege(current_user,'app.operating_reminder_sends','INSERT') AND has_table_privilege(current_user,'app.operating_reminder_sends','UPDATE')
 AND has_table_privilege(current_user,'app.operating_reminder_items','SELECT') AND has_table_privilege(current_user,'app.operating_reminder_items','INSERT')
 AND (SELECT count(*)=10 FROM information_schema.columns WHERE table_schema='app' AND table_name='operating_reminder_settings' AND column_name IN ('wechat_enabled','feishu_enabled','feishu_ciphertext','feishu_key_id','wecom_enabled','wecom_ciphertext','wecom_key_id','wechat_daily_scan_at','feishu_daily_scan_at','wecom_daily_scan_at'))
 AND (SELECT count(*)=2 FROM information_schema.columns WHERE table_schema='app' AND table_name IN ('operating_reminder_items','operating_reminder_sends') AND column_name='channel')`).Scan(&ready)
	if err != nil || !ready {
		return errReminderUnavailable
	}
	s.remindersEnabled = true
	return nil
}
func (s *AccountServices) reminderView(ctx context.Context, owner string) (reminderView, error) {
	v := reminderView{reminderSettings: defaultReminderSettings(), Available: s.remindersEnabled}
	var raw []byte
	var keyID string
	err := s.db.QueryRow(ctx, `SELECT settings,encrypted_send_key IS NOT NULL,key_id FROM app.operating_reminder_settings WHERE owner_user_id=$1::uuid`, owner).Scan(&raw, &v.KeyConfigured, &keyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	if err = json.Unmarshal(raw, &v.reminderSettings); err != nil {
		return v, err
	}
	v.NeedsRebind = v.KeyConfigured && keyID != s.keyID
	err = s.db.QueryRow(ctx, `SELECT CASE WHEN cancelled_at IS NOT NULL THEN 'not_dispatched' ELSE state END FROM app.operating_reminder_sends WHERE owner_user_id=$1::uuid AND channel='wechat' ORDER BY created_at DESC LIMIT 1`, owner).Scan(&v.LastState)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return v, err
}
func (s *AccountServices) saveReminder(ctx context.Context, owner string, v reminderInput) error {
	if !v.reminderSettings.valid() {
		return errReminderInvalid
	}
	var ciphertext []byte
	if v.SendKey != nil && *v.SendKey != "" {
		if !reminderSendKey.MatchString(*v.SendKey) {
			return errReminderInvalid
		}
		var err error
		ciphertext, err = s.encrypt(owner, "operating-reminder", []byte(*v.SendKey))
		if err != nil {
			return err
		}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO app.users(id) VALUES($1::uuid) ON CONFLICT DO NOTHING`, owner); err != nil {
		return err
	}
	var n int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id::text=ANY($2::text[]) AND status='connected' AND marketplaces_status='verified'`, owner, v.Stores).Scan(&n); err != nil {
		return err
	}
	if n != len(v.Stores) {
		return errReminderInvalid
	}
	raw, err := json.Marshal(v.reminderSettings)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO app.operating_reminder_settings(owner_user_id,settings,encrypted_send_key,key_id,wechat_enabled)
 VALUES($1::uuid,$2::jsonb,$3,$4,$3::bytea IS NOT NULL) ON CONFLICT(owner_user_id) DO UPDATE SET settings=EXCLUDED.settings,
 encrypted_send_key=CASE WHEN $5 THEN EXCLUDED.encrypted_send_key ELSE app.operating_reminder_settings.encrypted_send_key END,
 key_id=CASE WHEN $5 THEN EXCLUDED.key_id ELSE app.operating_reminder_settings.key_id END,
 wechat_enabled=CASE WHEN $5 AND EXCLUDED.encrypted_send_key IS NULL THEN false WHEN $5 AND app.operating_reminder_settings.encrypted_send_key IS NULL THEN true ELSE app.operating_reminder_settings.wechat_enabled END, updated_at=now()`,
		owner, raw, ciphertext, func() string {
			if len(ciphertext) == 0 {
				return ""
			}
			return s.keyID
		}(), v.SendKey != nil)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type reminderSender func(context.Context, string, string) string
type reminderDispatch struct {
	id, key, title, day, kind, channel string
	configDigest                       [32]byte
	factDigest                         [32]byte
}
type reminderFact struct{ hash, store, kind, stamp string }

func reminderConfigDigest(raw, sealed []byte, keyID string) [32]byte {
	b, _ := json.Marshal([][]byte{raw, sealed, []byte(keyID)})
	return sha256.Sum256(b)
}

// The exact selected store scope and candidate set are re-read at the final
// permission transaction; stable hashes are for daily dedup, not freshness.
func reminderFacts(ctx context.Context, tx pgx.Tx, owner string, v reminderSettings, kind string, now time.Time) ([]reminderFact, [32]byte, error) {
	var zero [32]byte
	storeRows, e := tx.Query(ctx, `SELECT id::text,seller_id,marketplaces::text,messages_enabled FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id::text=ANY($2::text[]) AND status='connected' AND marketplaces_status='verified' AND operations_enabled ORDER BY id FOR UPDATE`, owner, v.Stores)
	if e != nil {
		return nil, zero, e
	}
	ids := []string{}
	scope := [][]any{}
	for storeRows.Next() {
		var id, seller, markets string
		var messages bool
		if e = storeRows.Scan(&id, &seller, &markets, &messages); e != nil {
			storeRows.Close()
			return nil, zero, e
		}
		ids = append(ids, id)
		scope = append(scope, []any{id, seller, markets, messages})
	}
	e = storeRows.Err()
	storeRows.Close()
	if e != nil {
		return nil, zero, e
	}
	facts := []reminderFact{}
	if len(ids) > 0 {
		rows, e := tx.Query(ctx, meli.OperatingReminderFactsSQL, owner, ids, v.Question.Hours, v.Message.Hours, v.Claim.Hours, v.ClaimDeadlineHours, v.Dispatch.Hours, kind == "urgent")
		if e != nil {
			return nil, zero, e
		}
		for rows.Next() {
			var store, site, seller, logistic, category, resource string
			var started time.Time
			var due *time.Time
			if e = rows.Scan(&store, &site, &seller, &logistic, &category, &resource, &started, &due); e != nil {
				rows.Close()
				return nil, zero, e
			}
			enabled := map[string]bool{"question": v.Question.Enabled, "message": v.Message.Enabled, "claim": v.Claim.Enabled, "dispatch": v.Dispatch.Enabled}[category]
			deadlineHours := v.ClaimDeadlineHours
			if category == "dispatch" {
				deadlineHours = v.Dispatch.Hours
			}
			if !enabled || (kind == "urgent" && (due == nil || due.After(now.Add(time.Duration(deadlineHours)*time.Hour)))) {
				continue
			}
			h := sha256.Sum256([]byte(strings.Join([]string{store, site, seller, logistic, category, resource}, "|")))
			stamp := started.UTC().Format(time.RFC3339Nano)
			if due != nil {
				stamp += "|" + due.UTC().Format(time.RFC3339Nano)
			}
			facts = append(facts, reminderFact{hex.EncodeToString(h[:]), store, category, stamp})
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, zero, e
		}
	}
	// Use exported strings in digest encoding; unexported struct fields marshal as {}.
	snapshots := [][]string{}
	for _, f := range facts {
		snapshots = append(snapshots, []string{f.hash, f.store, f.kind, f.stamp})
	}
	b, _ := json.Marshal([]any{scope, snapshots})
	return facts, sha256.Sum256(b), nil
}

// A reserved send is initially unknown and counts toward the daily allowance
// even if the caller crashes or the provider outcome is not known.
func (s *AccountServices) reserveReminder(ctx context.Context, owner string, test bool) (reminderDispatch, error) {
	return s.reserveChannel(ctx, owner, "wechat", test)
}
func (s *AccountServices) reserveChannel(ctx context.Context, owner, channel string, test bool) (out reminderDispatch, err error) {
	out.channel = channel
	if !s.remindersEnabled {
		return out, errReminderUnavailable
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	var raw, sealed []byte
	var keyID string
	var now time.Time
	var channelOn bool
	raw, sealed, keyID, channelOn, err = readReminderChannel(ctx, tx, owner, channel)
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return out, errReminderUnavailable
	}
	if err != nil {
		return out, err
	}
	var v reminderSettings
	if json.Unmarshal(raw, &v) != nil || !v.valid() || len(sealed) == 0 || keyID != s.keyID {
		return out, errReminderUnavailable
	}
	if !test && (!v.Enabled || !channelOn) {
		return out, nil
	}
	key, err := s.decrypt(owner, reminderChannelAAD(channel), sealed)
	if err != nil || !validChannelCredential(channel, string(key)) {
		return out, errReminderUnavailable
	}
	// Only reservations that provably never obtained a permit may expire.
	if _, err = tx.Exec(ctx, `UPDATE app.operating_reminder_sends SET cancelled_at=clock_timestamp() WHERE owner_user_id=$1::uuid AND channel=$2 AND reservation_v2 AND state='unknown' AND permitted_at IS NULL AND cancelled_at IS NULL AND created_at<clock_timestamp()-interval '30 seconds'`, owner, channel); err != nil {
		return out, err
	}
	local := now.In(reminderZone)
	day := local.Format("2006-01-02")
	var count int
	var daily bool
	if err = tx.QueryRow(ctx, `SELECT count(*),COALESCE(bool_or(kind='daily'),false) FROM app.operating_reminder_sends WHERE owner_user_id=$1::uuid AND day=$2::date AND channel=$3 AND cancelled_at IS NULL`, owner, day, channel).Scan(&count, &daily); err != nil {
		return out, err
	}
	if test {
		var blocked bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.operating_reminder_sends WHERE owner_user_id=$1::uuid AND day=$2::date AND channel=$3 AND kind='test' AND cancelled_at IS NULL AND (state='unknown' OR created_at>now()-interval '10 seconds'))`, owner, day, channel).Scan(&blocked); err != nil {
			return out, err
		}
		if blocked {
			return out, errReminderQuota
		}
	}
	if count >= 5 {
		return out, errReminderQuota
	}
	kind := "test"
	title := "UNA Seller 经营提醒测试"
	if !test {
		var lastScan *time.Time
		if err = tx.QueryRow(ctx, "SELECT "+channel+"_daily_scan_at FROM app.operating_reminder_settings WHERE owner_user_id=$1::uuid", owner).Scan(&lastScan); err != nil {
			return out, err
		}
		if !daily && local.Hour()*60+local.Minute() >= v.DailyMinute && (lastScan == nil || now.Sub(*lastScan) >= 30*time.Minute) {
			kind = "daily"
		} else if v.Urgent {
			kind = "urgent"
		} else {
			return out, nil
		}
		items, digest, e := reminderFacts(ctx, tx, owner, v, kind, now)
		if e != nil {
			return out, e
		}
		out.factDigest = digest
		hashes := []string{}
		for _, i := range items {
			hashes = append(hashes, i.hash)
		}
		var pending bool
		if len(hashes) > 0 {
			if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM unnest($4::text[]) h WHERE NOT EXISTS(SELECT 1 FROM app.operating_reminder_items WHERE owner_user_id=$1::uuid AND day=$2::date AND channel=$3 AND item_hash=h))`, owner, day, channel, hashes).Scan(&pending); e != nil {
				return out, e
			}
		}
		if !pending {
			if kind == "daily" {
				if _, e = tx.Exec(ctx, "UPDATE app.operating_reminder_settings SET "+channel+"_daily_scan_at=clock_timestamp() WHERE owner_user_id=$1::uuid", owner); e != nil {
					return out, e
				}
			}
			return out, tx.Commit(ctx)
		}

	}
	if err = tx.QueryRow(ctx, `INSERT INTO app.operating_reminder_sends(owner_user_id,day,kind,channel,reservation_v2) VALUES($1::uuid,$2::date,$3,$4,true) RETURNING id::text`, owner, day, kind, channel).Scan(&out.id); err != nil {
		return reminderDispatch{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return reminderDispatch{}, err
	}
	out.day = day
	out.kind = kind
	out.configDigest = reminderConfigDigest(raw, sealed, fmt.Sprintf("%s|%t", keyID, channelOn))
	out.key = string(key)
	out.title = title
	return out, nil
}

// Permit commit is the linearization point. Changes before it cancel the
// reservation without contacting the provider. Changes after it cannot undo
// a dispatched request. No DB transaction is held during HTTP.
func (s *AccountServices) permitReminder(ctx context.Context, owner string, d *reminderDispatch) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !s.remindersEnabled {
		return false, errReminderUnavailable
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var raw, sealed []byte
	var keyID string
	var channelOn bool
	raw, sealed, keyID, channelOn, err = readReminderChannel(ctx, tx, owner, d.channel)
	if err != nil {
		return false, err
	}
	var now time.Time
	if err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return false, err
	}
	var pending bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.operating_reminder_sends WHERE owner_user_id=$1::uuid AND id=$2::uuid AND channel=$3 AND permitted_at IS NULL AND cancelled_at IS NULL AND state='unknown')`, owner, d.id, d.channel).Scan(&pending); err != nil {
		return false, err
	}
	if !pending {
		return false, nil
	}
	valid := now.In(reminderZone).Format("2006-01-02") == d.day && reminderConfigDigest(raw, sealed, fmt.Sprintf("%s|%t", keyID, channelOn)) == d.configDigest
	if valid && d.kind != "test" {
		var v reminderSettings
		valid = json.Unmarshal(raw, &v) == nil && v.valid() && v.Enabled && channelOn
		if valid {
			items, digest, e := reminderFacts(ctx, tx, owner, v, d.kind, now)
			if e != nil {
				return false, e
			}
			valid = digest == d.factDigest
			if valid {
				counts := map[string]int{}
				stores := map[string]bool{}
				for _, i := range items {
					tag, e := tx.Exec(ctx, `INSERT INTO app.operating_reminder_items(owner_user_id,day,item_hash,channel) VALUES($1::uuid,$2::date,$3,$4) ON CONFLICT DO NOTHING`, owner, d.day, i.hash, d.channel)
					if e != nil {
						return false, e
					}
					if tag.RowsAffected() == 1 {
						counts[i.kind]++
						stores[i.store] = true
					}
				}
				total := counts["question"] + counts["message"] + counts["claim"] + counts["dispatch"]
				valid = total > 0
				if valid {
					d.title = fmt.Sprintf("经营待核对%d项/%d店 问%d 消%d 索%d 发%d", total, len(stores), counts["question"], counts["message"], counts["claim"], counts["dispatch"])
					if d.kind == "urgent" {
						d.title = "截止紧急 " + d.title
					}
					if len([]rune(d.title)) > 32 {
						d.title = fmt.Sprintf("经营待核对%d项/%d店", total, len(stores))
						if d.kind == "urgent" {
							d.title = "截止紧急 " + d.title
						}
					}
				}
			}
		}
	}
	if !valid {
		_, err = tx.Exec(ctx, `UPDATE app.operating_reminder_sends SET cancelled_at=clock_timestamp() WHERE owner_user_id=$1::uuid AND id=$2::uuid AND permitted_at IS NULL AND cancelled_at IS NULL`, owner, d.id)
		if err != nil {
			return false, err
		}
		return false, tx.Commit(ctx)
	}
	tag, err := tx.Exec(ctx, `UPDATE app.operating_reminder_sends SET permitted_at=clock_timestamp() WHERE owner_user_id=$1::uuid AND id=$2::uuid AND day=$3::date AND kind=$4 AND channel=$5 AND state='unknown' AND permitted_at IS NULL AND cancelled_at IS NULL AND day=(clock_timestamp() AT TIME ZONE 'Asia/Shanghai')::date`, owner, d.id, d.day, d.kind, d.channel)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() != 1 {
		return false, nil
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
func sendServerChan(ctx context.Context, key, title string) string {
	return sendServerChanTransport(ctx, key, title, nil)
}
func sendServerChanTransport(ctx context.Context, key, title string, transport http.RoundTripper) string {
	if !reminderSendKey.MatchString(key) {
		return "rejected"
	}
	body := url.Values{"title": {title}, "channel": {"9"}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://sctapi.ftqq.com/"+key+".send", strings.NewReader(body))
	if err != nil {
		return "rejected"
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "unknown"
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "unknown"
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil || len(b) > 65536 {
		return "unknown"
	}
	var payload struct {
		Code *int `json:"code"`
	}
	if json.Unmarshal(b, &payload) != nil || payload.Code == nil {
		return "unknown"
	}
	if *payload.Code == 0 {
		return "accepted"
	}
	return "rejected"
}
func (s *AccountServices) dispatchReminder(ctx context.Context, owner string, test bool, sender reminderSender) (string, error) {
	d, err := s.reserveReminder(ctx, owner, test)
	if err != nil || d.id == "" {
		return "", err
	}
	return s.dispatchReservedReminder(ctx, owner, d, sender)
}
func (s *AccountServices) dispatchReservedReminder(ctx context.Context, owner string, d reminderDispatch, sender reminderSender) (string, error) {
	permitted, err := s.permitReminder(ctx, owner, &d)
	if err != nil {
		return "unknown", err
	}
	if !permitted {
		return "not_dispatched", nil
	}
	state := sender(ctx, d.key, d.title)
	if state != "accepted" && state != "rejected" {
		state = "unknown"
	}
	// If persistence fails the initial unknown is kept; never re-dispatch.
	if _, err = s.db.Exec(ctx, `UPDATE app.operating_reminder_sends SET state=$3 WHERE owner_user_id=$1::uuid AND id=$2::uuid AND state='unknown' AND permitted_at IS NOT NULL AND cancelled_at IS NULL`, owner, d.id, state); err != nil {
		return "unknown", err
	}
	return state, nil
}

// Look ahead one row to wrap immediately for small accounts; larger
// populations progress through bounded UUID pages instead of starving the tail.
func (s *AccountServices) reminderOwnerPage(ctx context.Context, after string, limit int) ([]string, string, error) {
	rows, err := s.db.Query(ctx, `SELECT owner_user_id::text FROM app.operating_reminder_settings WHERE (NULLIF($1,'')::uuid IS NULL OR owner_user_id>NULLIF($1,'')::uuid) AND settings->>'enabled'='true' AND (encrypted_send_key IS NOT NULL OR feishu_ciphertext IS NOT NULL OR wecom_ciphertext IS NOT NULL) ORDER BY owner_user_id LIMIT $2`, after, limit+1)
	if err != nil {
		return nil, after, err
	}
	defer rows.Close()
	owners := []string{}
	for rows.Next() {
		var owner string
		if e := rows.Scan(&owner); e != nil {
			return nil, after, e
		}
		owners = append(owners, owner)
	}
	if e := rows.Err(); e != nil {
		return nil, after, e
	}
	if len(owners) > limit {
		return owners[:limit], owners[limit-1], nil
	}
	return owners, "", nil
}
func (s *AccountServices) RunOperatingReminders(ctx context.Context) {
	if !s.remindersEnabled {
		return
	}
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	cursor := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		scanCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		owners, next, err := s.reminderOwnerPage(scanCtx, cursor, 1000)
		cancel()
		if err != nil {
			continue
		}
		cursor = next

		for _, owner := range owners {
			if ctx.Err() != nil {
				return
			}
			for _, channel := range []string{"wechat", "feishu", "wecom"} {
				call, cancel := context.WithTimeout(ctx, 12*time.Second)
				d, e := s.reserveChannel(call, owner, channel, false)
				if e == nil && d.id != "" {
					_, _ = s.dispatchReservedReminder(call, owner, d, channelSender(channel))
				}
				cancel()
			}
		}
	}
}
func (a collectionAPI) operatingReminders(s *AccountServices, test bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if s == nil {
			writeError(w, 503, "经营提醒密钥功能未启用")
			return
		}
		if test {
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			state, err := s.dispatchReminder(r.Context(), owner, true, sendServerChan)
			if errors.Is(err, errReminderQuota) {
				writeError(w, 429, "今日提醒额度已用完")
				return
			}
			if errors.Is(err, errReminderUnavailable) {
				writeError(w, 503, "经营提醒未启用或密钥需重新绑定")
				return
			}
			if err != nil {
				writeError(w, 503, "推送结果待核实，勿重复发送")
				return
			}
			writeJSON(w, 200, map[string]string{"state": state})
			return
		}
		if r.Method == http.MethodPut {
			var v reminderInput
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
			dec.DisallowUnknownFields()
			if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF {
				writeError(w, 400, "经营提醒设置无效")
				return
			}
			if err := s.saveReminder(r.Context(), owner, v); err != nil {
				if errors.Is(err, errReminderInvalid) {
					writeError(w, 422, "店铺、时间或 SendKey 无效")
					return
				}
				writeError(w, 503, "设置结果待核实，请重新读取")
				return
			}
		} else if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		v, err := s.reminderView(r.Context(), owner)
		if err != nil {
			writeError(w, 503, "经营提醒设置暂不可用")
			return
		}
		writeJSON(w, 200, v)
	}
}
