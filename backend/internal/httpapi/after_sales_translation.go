package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	draftTranslationMaxChars = 500
	draftTranslationInterval = 3 * time.Second
	draftTranslationWindow   = 10 * time.Minute
	draftTranslationRequests = 60
	draftTranslationChars    = 15000
	draftTranslationOwners   = 1024
	draftTranslationParallel = 3
)

var (
	errDraftTranslationBusy       = errors.New("draft translation rate limited")
	errDraftTranslationFailed     = errors.New("draft translation unavailable")
	errDraftTranslationParagraphs = errors.New("draft translation contains unsupported paragraphs")
)

// This is a conservative guard for obvious identifiers, links and credentials;
// it is not a redaction engine and cannot identify all personal information.
var draftTranslationSensitive = regexp.MustCompile(`(?i)(?:https?\s*://|\bwww\.|\bmailto:|\b[\w.+-]+@[\w.-]+\.[a-z]{2,}\b|(?:\b(?:authorization|api[_ -]?key|access[_ -]?token|password)\s*[:=]|(?:密码|密钥|令牌|联系人|微信|手机号|身份证号)\s*[:：=])|\bbearer[ \t]+[a-z0-9._~-]{12,}|\bsk-[a-z0-9_-]{12,})`)
var draftTranslationNumber = regexp.MustCompile(`\+?[0-9](?:[ \t().-]*[0-9]){8,}`)
var draftTranslationDateTime = regexp.MustCompile(`(?:19|20)[0-9]{2}-[0-9]{2}-[0-9]{2}[ T][0-9]{2}:[0-9]{2}(?::[0-9]{2})?`)

// Only a whole numeric match lying inside a valid, standalone ISO-like
// date and time is exempt. Do not strip dates before matching numeric IDs:
// adjoining digits must remain part of the original suspicious match.
func containsDraftTranslationSensitive(text string) bool {
	if draftTranslationSensitive.MatchString(text) {
		return true
	}
	dates := draftTranslationDateTime.FindAllStringIndex(text, -1)
	for _, number := range draftTranslationNumber.FindAllStringIndex(text, -1) {
		exempt := false
		for _, date := range dates {
			if number[0] < date[0] || number[1] > date[1] {
				continue
			}
			// Avoid recognizing part of a telephone, ID, token or longer time.
			boundary := func(b byte) bool {
				return !(b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' ||
					b >= 'a' && b <= 'z' || strings.ContainsRune("+_-.:()", rune(b)))
			}
			if (date[0] > 0 && !boundary(text[date[0]-1])) || (date[1] < len(text) && !boundary(text[date[1]])) {
				continue
			}
			value := strings.Replace(text[date[0]:date[1]], "T", " ", 1)
			layout := "2006-01-02 15:04"
			if len(value) == 19 {
				layout += ":05"
			}
			if _, err := time.Parse(layout, value); err == nil {
				exempt = true
				break
			}
		}
		if !exempt {
			return true
		}
	}
	return false
}

type draftTranslationResolver func(context.Context, string) (*TranslationService, error)

type draftTranslationBudget struct {
	mu     sync.Mutex
	active int
	owners map[string]draftTranslationUsage
}

type draftTranslationUsage struct {
	active          bool
	next, expires   time.Time
	requests, chars int
}

// Keep owner quotas outside the provider cache: rotating a key or evicting a
// cached provider must not reset this HTTP capability's current rate budget.
func (b *draftTranslationBudget) acquire(owner string, chars int, now time.Time) (func(), bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active >= draftTranslationParallel {
		return nil, false
	}
	for id, usage := range b.owners {
		if !usage.active && !now.Before(usage.expires) {
			delete(b.owners, id)
		}
	}
	usage, exists := b.owners[owner]
	if usage.active || now.Before(usage.next) || (!exists && len(b.owners) >= draftTranslationOwners) {
		return nil, false
	}
	if !exists {
		usage.expires = now.Add(draftTranslationWindow)
	}
	if usage.requests >= draftTranslationRequests || chars > draftTranslationChars-usage.chars {
		return nil, false
	}
	usage.requests++
	usage.chars += chars
	usage.active = true
	usage.next = now.Add(draftTranslationInterval)
	b.owners[owner] = usage
	b.active++
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		usage := b.owners[owner]
		usage.active = false
		b.owners[owner] = usage
		b.active--
	}, true
}

func validDraftTranslationText(text string) bool {
	if strings.TrimSpace(text) == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > draftTranslationMaxChars {
		return false
	}
	return validDraftTranslationCharacters(text)
}

func validDraftTranslationCharacters(text string) bool {
	for _, c := range text {
		if unicode.IsControl(c) && c != '\n' && c != '\t' {
			return false
		}
	}
	return true
}

// translateAfterSalesDraft is intentionally separate from metadata translation:
// private user-selected message text never enters cache, pending flights, or logs.
// It shares the account provider's gate and cooldown, not its metadata cache.
// The result is editable text, never a persisted or transmitted business reply.
func (s *TranslationService) translateAfterSalesDraft(ctx context.Context, target, text string) (string, error) {
	if s == nil || ctx.Err() != nil || !validDraftTranslationText(text) || containsDraftTranslationSensitive(text) {
		return "", errDraftTranslationFailed
	}
	if target != "zh" && target != "es" && target != "pt" {
		return "", errDraftTranslationFailed
	}
	select {
	case s.providerGate <- struct{}{}:
		defer func() { <-s.providerGate }()
	default:
		return "", errDraftTranslationBusy
	}
	if ctx.Err() != nil {
		return "", errDraftTranslationFailed
	}
	var translated string
	switch p := s.provider.(type) {
	case *azureTranslationProvider:
		if time.Now().Before(p.retryAfter) {
			return "", errDraftTranslationBusy
		}
		if target == "zh" {
			target = translationTarget
		}
		if result := p.translateTo(ctx, "", target, []string{text}); len(result) == 1 {
			translated = result[0]
		}
	case *baiduTranslationProvider:
		if target == "es" {
			target = "spa"
		}
		if time.Now().Before(p.retryAfter) {
			return "", errDraftTranslationBusy
		}
		// Baidu returns one row per LF-separated entry. Refuse blank/ambiguous
		// paragraphs and require every returned source row to match exactly.
		parts := strings.Split(text, "\n")
		indexes := make([]int, len(parts))
		out := make([]string, len(parts))
		for i, part := range parts {
			if strings.TrimSpace(part) == "" {
				return "", errDraftTranslationParagraphs
			}
			indexes[i] = i
		}
		// Never use the metadata adapter's automatic retry loop for private text.
		ok, _ := p.attemptBatchTo(ctx, "auto", target, parts, indexes, out, text)
		if ok {
			for _, item := range out {
				if !validTranslatedText(item) {
					return "", errDraftTranslationFailed
				}
			}
			translated = strings.Join(out, "\n")
		}
	case *volcengineTranslationProvider:
		if time.Now().Before(p.retryAfter) {
			return "", errDraftTranslationBusy
		}
		out := make([]string, 1)
		if p.translateBatchTo(ctx, "", target, []string{text}, []int{0}, out) {
			translated = out[0]
		}
	default:
		return "", errDraftTranslationFailed
	}
	if ctx.Err() != nil || !validTranslatedText(translated) || !utf8.ValidString(translated) || !validDraftTranslationCharacters(translated) {
		return "", errDraftTranslationFailed
	}
	return translated, nil
}

func writeDraftTranslationError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func (a collectionAPI) afterSalesDraftTranslation(resolve draftTranslationResolver) http.HandlerFunc {
	budget := &draftTranslationBudget{owners: make(map[string]draftTranslationUsage)}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeDraftTranslationError(w, http.StatusMethodNotAllowed, "after_sales_translation_method", "此接口仅支持用户主动发起翻译")
			return
		}
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		var request struct {
			Text      string `json:"text"`
			Target    string `json:"target_language"`
			Confirmed bool   `json:"confirmed_provider"`
		}
		body, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if readErr != nil || !utf8.Valid(body) || decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || !request.Confirmed ||
			!validDraftTranslationText(request.Text) || (request.Target != "zh" && request.Target != "es" && request.Target != "pt") {
			writeDraftTranslationError(w, http.StatusBadRequest, "after_sales_translation_invalid", "请确认将本次文字提交给已配置的翻译服务，输入 1–500 字符并选择中文、西语或葡语")
			return
		}
		if containsDraftTranslationSensitive(request.Text) {
			writeDraftTranslationError(w, http.StatusUnprocessableEntity, "after_sales_translation_sensitive", "请先去除订单号、联系方式、链接或凭据等敏感内容，再翻译所需文字")
			return
		}
		if resolve == nil {
			writeDraftTranslationError(w, http.StatusServiceUnavailable, "after_sales_translation_unconfigured", "请先在账号管理绑定个人翻译服务")
			return
		}
		release, allowed := budget.acquire(owner, utf8.RuneCountInString(request.Text), time.Now())
		if !allowed {
			writeDraftTranslationError(w, http.StatusTooManyRequests, "after_sales_translation_limited", "本次翻译频率或字符额度已达上限，请稍后手动重试")
			return
		}
		defer release()
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		// Resolve only the authenticated owner's personal key. No operator-owned
		// public metadata/translation key is a fallback for customer messages.
		service, err := resolve(ctx, owner)
		switch {
		case errors.Is(err, errAccountCredentialRebind):
			writeDraftTranslationError(w, http.StatusConflict, "after_sales_translation_rebind", "账号翻译 Key 已失效，请进入账号管理重新绑定")
			return
		case err != nil:
			writeDraftTranslationError(w, http.StatusServiceUnavailable, "after_sales_translation_config_unavailable", "无法读取当前账号翻译配置")
			return
		case service == nil:
			writeDraftTranslationError(w, http.StatusServiceUnavailable, "after_sales_translation_unconfigured", "请先在账号管理绑定个人翻译服务")
			return
		}
		translated, err := service.translateAfterSalesDraft(ctx, request.Target, request.Text)
		switch {
		case errors.Is(err, errDraftTranslationBusy):
			writeDraftTranslationError(w, http.StatusTooManyRequests, "after_sales_translation_busy", "翻译服务正在处理或冷却，请稍后手动重试")
		case errors.Is(err, errDraftTranslationParagraphs):
			writeDraftTranslationError(w, http.StatusUnprocessableEntity, "after_sales_translation_paragraphs", "当前翻译服务不支持含空行的文字，请调整后手动重试")
		case err != nil:
			writeDraftTranslationError(w, http.StatusServiceUnavailable, "after_sales_translation_unavailable", "翻译暂未成功，原文不变；未发送任何回复")
		default:
			writeJSON(w, http.StatusOK, map[string]string{"text": translated})
		}
	}
}
