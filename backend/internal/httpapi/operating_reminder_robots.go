package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const robotTokenPattern = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`

var feishuWebhook = regexp.MustCompile(`^https://open\.feishu\.cn/open-apis/bot/v2/hook/(` + robotTokenPattern + `)$`)
var wecomWebhook = regexp.MustCompile(`^https://qyapi\.weixin\.qq\.com/cgi-bin/webhook/send\?key=(` + robotTokenPattern + `)$`)
var robotToken = regexp.MustCompile(`^` + robotTokenPattern + `$`)

type robotCredential struct {
	Token  string `json:"token"`
	Secret string `json:"secret,omitempty"`
}
type reminderChannelView struct {
	Enabled     bool   `json:"enabled"`
	Configured  bool   `json:"configured"`
	NeedsRebind bool   `json:"needs_rebind"`
	Available   bool   `json:"available"`
	LastState   string `json:"last_state"`
}
type reminderChannelInput struct {
	Enabled bool    `json:"enabled"`
	Webhook *string `json:"webhook,omitempty"`
	Secret  *string `json:"secret,omitempty"`
	SendKey *string `json:"send_key,omitempty"`
}

func reminderChannelAAD(channel string) string {
	if channel == "wechat" {
		return "operating-reminder"
	}
	return "operating-reminder-" + channel
}
func reminderChannelColumns(channel string) (enabled, cipher, keyID string, ok bool) {
	switch channel {
	case "wechat":
		return "wechat_enabled", "encrypted_send_key", "key_id", true
	case "feishu":
		return "feishu_enabled", "feishu_ciphertext", "feishu_key_id", true
	case "wecom":
		return "wecom_enabled", "wecom_ciphertext", "wecom_key_id", true
	}
	return "", "", "", false
}
func readReminderChannel(ctx context.Context, tx pgx.Tx, owner, channel string) (raw, sealed []byte, keyID string, enabled bool, err error) {
	e, c, k, ok := reminderChannelColumns(channel)
	if !ok {
		return nil, nil, "", false, errReminderInvalid
	}
	err = tx.QueryRow(ctx, "SELECT settings,"+c+","+k+","+e+" FROM app.operating_reminder_settings WHERE owner_user_id=$1::uuid FOR UPDATE", owner).Scan(&raw, &sealed, &keyID, &enabled)
	return
}
func parseRobotCredential(channel, webhook, secret string) (robotCredential, error) {
	var m []string
	switch channel {
	case "feishu":
		m = feishuWebhook.FindStringSubmatch(webhook)
	case "wecom":
		m = wecomWebhook.FindStringSubmatch(webhook)
		if secret != "" {
			return robotCredential{}, errReminderInvalid
		}
	}
	if len(m) != 2 || len(secret) > 512 || strings.ContainsAny(secret, "\r\n") {
		return robotCredential{}, errReminderInvalid
	}
	return robotCredential{m[1], secret}, nil
}
func validChannelCredential(channel, key string) bool {
	if channel == "wechat" {
		return reminderSendKey.MatchString(key)
	}
	var v robotCredential
	return json.Unmarshal([]byte(key), &v) == nil && robotToken.MatchString(v.Token) && len(v.Secret) <= 512 && !strings.ContainsAny(v.Secret, "\r\n") && (channel == "feishu" || channel == "wecom" && v.Secret == "")
}
func channelSender(channel string) reminderSender {
	if channel == "wechat" {
		return sendServerChan
	}
	return func(ctx context.Context, key, title string) string {
		return sendRobot(ctx, channel, key, title, nil, time.Now())
	}
}
func sendRobot(ctx context.Context, channel, key, title string, transport http.RoundTripper, now time.Time) string {
	if !validChannelCredential(channel, key) || channel == "wechat" {
		return "rejected"
	}
	var v robotCredential
	_ = json.Unmarshal([]byte(key), &v)
	var endpoint string
	var body map[string]any
	var responseField string
	switch channel {
	case "feishu":
		endpoint = "https://open.feishu.cn/open-apis/bot/v2/hook/" + v.Token
		body = map[string]any{"msg_type": "text", "content": map[string]string{"text": title}}
		if v.Secret != "" {
			ts := strconv.FormatInt(now.Unix(), 10)
			mac := hmac.New(sha256.New, []byte(ts+"\n"+v.Secret))
			body["timestamp"] = ts
			body["sign"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
		responseField = "code"
	case "wecom":
		endpoint = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=" + v.Token
		body = map[string]any{"msgtype": "text", "text": map[string]string{"content": title}}
		responseField = "errcode"
	}
	b, e := json.Marshal(body)
	if e != nil {
		return "rejected"
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(b)))
	if e != nil {
		return "rejected"
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		return "unknown"
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "unknown"
	}
	b, e = io.ReadAll(io.LimitReader(res.Body, 65537))
	if e != nil || len(b) > 65536 {
		return "unknown"
	}
	var out map[string]json.RawMessage
	if json.Unmarshal(b, &out) != nil {
		return "unknown"
	}
	var code *int
	if json.Unmarshal(out[responseField], &code) != nil || code == nil {
		return "unknown"
	}
	if *code == 0 {
		return "accepted"
	}
	return "rejected"
}
func (s *AccountServices) reminderChannelView(ctx context.Context, owner, channel string) (reminderChannelView, error) {
	v := reminderChannelView{Available: s.remindersEnabled}
	e, c, k, ok := reminderChannelColumns(channel)
	if !ok {
		return v, errReminderInvalid
	}
	var keyID string
	err := s.db.QueryRow(ctx, "SELECT "+e+","+c+" IS NOT NULL,"+k+" FROM app.operating_reminder_settings WHERE owner_user_id=$1::uuid", owner).Scan(&v.Enabled, &v.Configured, &keyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	v.NeedsRebind = v.Configured && keyID != s.keyID
	err = s.db.QueryRow(ctx, `SELECT CASE WHEN cancelled_at IS NOT NULL THEN 'not_dispatched' ELSE state END FROM app.operating_reminder_sends WHERE owner_user_id=$1::uuid AND channel=$2 ORDER BY created_at DESC LIMIT 1`, owner, channel).Scan(&v.LastState)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return v, err
}
func (s *AccountServices) saveReminderChannel(ctx context.Context, owner, channel string, v reminderChannelInput) error {
	col, c, k, ok := reminderChannelColumns(channel)
	if !ok {
		return errReminderInvalid
	}
	if channel == "wechat" && (v.Webhook != nil || v.Secret != nil) || channel != "wechat" && v.SendKey != nil || v.Webhook == nil && v.Secret != nil {
		return errReminderInvalid
	}
	var sealed []byte
	changed := v.Webhook != nil || v.SendKey != nil
	if v.SendKey != nil && *v.SendKey != "" {
		if !reminderSendKey.MatchString(*v.SendKey) {
			return errReminderInvalid
		}
		var e error
		sealed, e = s.encrypt(owner, reminderChannelAAD(channel), []byte(*v.SendKey))
		if e != nil {
			return e
		}
	}
	if changed && ((v.SendKey != nil && *v.SendKey == "") || (v.Webhook != nil && *v.Webhook == "")) {
		v.Enabled = false
	}
	if v.Webhook != nil && *v.Webhook != "" {
		secret := ""
		if v.Secret != nil {
			secret = *v.Secret
		}
		creds, e := parseRobotCredential(channel, *v.Webhook, secret)
		if e != nil {
			return e
		}
		b, _ := json.Marshal(creds)
		sealed, e = s.encrypt(owner, reminderChannelAAD(channel), b)
		if e != nil {
			return e
		}
	}
	tx, e := s.db.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `INSERT INTO app.users(id) VALUES($1::uuid) ON CONFLICT DO NOTHING`, owner); e != nil {
		return e
	}
	defaults, _ := json.Marshal(defaultReminderSettings())
	if _, e = tx.Exec(ctx, `INSERT INTO app.operating_reminder_settings(owner_user_id,settings,wechat_enabled) VALUES($1::uuid,$2::jsonb,false) ON CONFLICT DO NOTHING`, owner, defaults); e != nil {
		return e
	}
	_, e = tx.Exec(ctx, "UPDATE app.operating_reminder_settings SET "+col+"=$2,"+c+"=CASE WHEN $3 THEN $4 ELSE "+c+" END,"+k+"=CASE WHEN $3 THEN $5 ELSE "+k+" END,updated_at=now() WHERE owner_user_id=$1::uuid", owner, v.Enabled, changed, sealed, func() string {
		if len(sealed) == 0 {
			return ""
		}
		return s.keyID
	}())
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (a collectionAPI) reminderChannels(s *AccountServices) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if s == nil {
			writeError(w, 503, "经营提醒暂不可用")
			return
		}
		channel := r.PathValue("channel")
		if _, _, _, ok := reminderChannelColumns(channel); !ok {
			writeError(w, 404, "渠道不存在")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/test") {
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			d, e := s.reserveChannel(r.Context(), owner, channel, true)
			if errors.Is(e, errReminderQuota) {
				writeError(w, 429, "今日额度或未知结果限制")
				return
			}
			if e != nil || d.id == "" {
				writeError(w, 503, "渠道暂不可用")
				return
			}
			state, e := s.dispatchReservedReminder(r.Context(), owner, d, channelSender(channel))
			if e != nil {
				writeError(w, 503, "结果待核实")
				return
			}
			writeJSON(w, 200, map[string]string{"state": state})
			return
		}
		if r.Method == http.MethodPut {
			var v reminderChannelInput
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			dec.DisallowUnknownFields()
			if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF {
				writeError(w, 400, "渠道设置无效")
				return
			}
			if e := s.saveReminderChannel(r.Context(), owner, channel, v); e != nil {
				if errors.Is(e, errReminderInvalid) {
					writeError(w, 422, "仅支持官方机器人地址")
					return
				}
				writeError(w, 503, "设置结果待核实")
				return
			}
		} else if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		v, e := s.reminderChannelView(r.Context(), owner, channel)
		if e != nil {
			writeError(w, 503, "渠道暂不可用")
			return
		}
		writeJSON(w, 200, v)
	}
}
