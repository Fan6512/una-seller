package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/aicore"
	"github.com/Fan6512/una-seller/backend/internal/collections"
)

type aiGroupCopyRequest struct {
	Operation       string              `json:"operation"`
	Step            string              `json:"step"`
	Revision        int64               `json:"expected_revision"`
	SourceProductID string              `json:"source_product_id,omitempty"`
	Value           json.RawMessage     `json:"value,omitempty"`
	Targets         []aiGroupCopyTarget `json:"targets,omitempty"`
}

type aiGroupTitleCandidate struct {
	English    string `json:"english"`
	Spanish    string `json:"spanish"`
	Portuguese string `json:"portuguese"`
	Adopted    bool   `json:"adopted,omitempty"`
}

type aiGroupEnglishCandidate struct {
	aiGroupEnglish
	Adopted bool `json:"adopted,omitempty"`
}

type aiGroupTranslationCandidate struct {
	Spanish      string   `json:"spanish"`
	Portuguese   string   `json:"portuguese"`
	ReviewTerms  []string `json:"review_terms,omitempty"`
	SourceDigest string   `json:"source_digest"`
	Adopted      bool     `json:"adopted,omitempty"`
}

type aiGroupCopyCandidates struct {
	InputDigest  string                           `json:"input_digest"`
	FactsVersion int64                            `json:"facts_version"`
	Titles       map[string]aiGroupTitleCandidate `json:"titles,omitempty"`
	English      *aiGroupEnglishCandidate         `json:"english,omitempty"`
	Translation  *aiGroupTranslationCandidate     `json:"translation,omitempty"`
}

func (in aiGroupCopyRequest) valid() bool {
	if in.Operation == "adopt_batch" {
		return in.Revision > 0 && in.Step == "batch" && in.SourceProductID == "" && len(in.Value) == 0 && validGroupAdoptionBatch(in.Targets)
	}
	if len(in.Targets) != 0 {
		return false
	}
	if in.Revision < 1 || (in.Operation == "save") != (len(in.Value) != 0) {
		return false
	}
	if in.Operation != "generate" && in.Operation != "save" && in.Operation != "adopt" {
		return false
	}
	switch in.Step {
	case "titles":
		return collections.ValidUserID(in.SourceProductID)
	case "english", "translate":
		return in.SourceProductID == ""
	default:
		return false
	}
}

func (c aiGroupCopyCandidates) current(s collections.ProductGroupAISnapshot) bool {
	return c.InputDigest == s.Digest && c.FactsVersion == s.FactsVersion && s.InputDigest == s.Digest
}

func (c aiGroupCopyCandidates) englishDigest() string {
	if c.English == nil {
		return ""
	}
	return collections.EnglishDescriptionDigest(c.English.Description)
}

// Editing, regeneration and adoption affect the group candidate only. A
// newly generated English candidate always invalidates any old translation.
func (c *aiGroupCopyCandidates) apply(in aiGroupCopyRequest, modelOutput string) bool {
	if in.Operation == "adopt" {
		switch in.Step {
		case "titles":
			v, ok := c.Titles[in.SourceProductID]
			if !ok {
				return false
			}
			v.Adopted = true
			c.Titles[in.SourceProductID] = v
		case "english":
			if c.English == nil {
				return false
			}
			c.English.Adopted = true
		case "translate":
			if c.Translation == nil || c.englishDigest() == "" || c.Translation.SourceDigest != c.englishDigest() {
				return false
			}
			c.Translation.Adopted = true
		}
		return true
	}
	switch in.Step {
	case "titles":
		if in.Operation == "save" {
			var v struct {
				English    string `json:"english"`
				Spanish    string `json:"spanish"`
				Portuguese string `json:"portuguese"`
			}
			if !strictAICopyJSON(string(in.Value), &v) {
				return false
			}
			value, _ := json.Marshal(aiCopyTitles{Titles: collections.LocalizedTitles{English: v.English, Spanish: v.Spanish, Portuguese: v.Portuguese}})
			modelOutput = string(value)
		}
		v, ok := parseAIGroupTitles(modelOutput)
		if !ok {
			return false
		}
		if c.Titles == nil {
			c.Titles = make(map[string]aiGroupTitleCandidate)
		}
		c.Titles[in.SourceProductID] = aiGroupTitleCandidate{English: v.Titles.English, Spanish: v.Titles.Spanish, Portuguese: v.Titles.Portuguese}
	case "english":
		if in.Operation == "save" {
			modelOutput = string(in.Value)
		}
		v, ok := parseAIGroupEnglish(modelOutput)
		if !ok {
			return false
		}
		if v.MissingFacts == nil {
			v.MissingFacts = []string{}
		}
		c.English = &aiGroupEnglishCandidate{aiGroupEnglish: v}
		c.Translation = nil
	case "translate":
		digest := c.englishDigest()
		if digest == "" {
			return false
		}
		if in.Operation == "save" {
			var v struct {
				Spanish     string   `json:"spanish"`
				Portuguese  string   `json:"portuguese"`
				ReviewTerms []string `json:"review_terms,omitempty"`
			}
			if c.Translation == nil || c.Translation.SourceDigest != digest || !strictAICopyJSON(string(in.Value), &v) {
				return false
			}
			value, _ := json.Marshal(aiCopyTranslation{Spanish: v.Spanish, Portuguese: v.Portuguese, ReviewTerms: append([]string{}, v.ReviewTerms...)})
			modelOutput = string(value)
		}
		v, ok := parseAICopyTranslation(modelOutput, c.English.Description)
		if !ok {
			return false
		}
		c.Translation = &aiGroupTranslationCandidate{Spanish: v.Spanish, Portuguese: v.Portuguese, ReviewTerms: v.ReviewTerms, SourceDigest: digest}
	}
	return true
}

// Provider data omits source/owner IDs and excluded text, as in AI-02. What
// is filtered here remains stored untouched and still participates in the CAS.
var aiGroupPrivateLabel = regexp.MustCompile(`(?i)\b(?:api[_ -]?key|authorization|password|access[_ -]?token|refresh[_ -]?token|secret|(?:supplier|customer)[_ -]?(?:name|contact|phone|email|address|password))\b|\b(?:oauth[_ -]?)?(?:token|credentials?)\s*"?\s*[:=]`)

// Chinese labels use an explicit separator rather than a Unicode word
// boundary. A label such as "微信：" is private; "支持微信支付" is not.
var aiGroupPrivateLabelZH = regexp.MustCompile(`(?:密[码碼]|口令|密[钥鑰]|令牌|[凭憑][证證]|[联聯][系繫]人|[联聯][系繫]方式|[联聯]絡人|微信(?:号|號)?|微訊(?:號)?|手机(?:号|号码)?|手機(?:號|號碼)?|[电電][话話]|[邮郵]箱|[邮郵]件地址|(?:收件|寄件|客[户戶]|供[应應]商)(?:姓名|地址|[电電][话話]))[\s\x{3000}]*"?[\s\x{3000}]*[:：=＝]`)

func groupCopyPrivateText(value string) bool {
	return aiGroupPrivateLabel.MatchString(value) || aiGroupPrivateLabelZH.MatchString(value)
}

func groupCopySafeText(value string, limit int) string {
	var kept []string
	size := 0
	for _, line := range strings.Split(value, "\n") {
		line = aiCopyFact(line, 1500)
		if line == "" || groupCopyPrivateText(line) {
			continue
		}
		size += len(line) + 1
		if size > limit {
			break
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func groupCopyModelInput(facts collections.ProductGroupFacts, members []collections.ProductGroupSourceInput) map[string]any {
	type source struct {
		Title        string   `json:"title,omitempty"`
		Description  string   `json:"description,omitempty"`
		BulletPoints []string `json:"bullet_points,omitempty"`
	}
	sources := make([]source, 0, len(members))
	for _, m := range members {
		var bullets []string
		_ = json.Unmarshal(m.BulletPoints, &bullets)
		v := source{Description: groupCopySafeText(m.Description, 8000)}
		if !groupCopyPrivateText(m.Title) {
			v.Title = aiCopyFact(m.Title, 500)
		}
		for _, bullet := range bullets {
			if safe := aiCopyFact(bullet, 500); safe != "" && !groupCopyPrivateText(safe) && len(v.BulletPoints) < 20 {
				v.BulletPoints = append(v.BulletPoints, safe)
			}
		}
		sources = append(sources, v)
	}
	out := map[string]any{
		"procurement_source_text": groupCopySafeText(facts.RawText, 20000),
		"sources":                 sources,
	}
	if safe := groupCopyConfirmedFacts(facts.Facts); len(safe) > 0 {
		out["confirmed_facts"] = safe
	}
	return out
}

// Forward only product fields understood by the copy prompt; arbitrary JSON
// keys and nested structures stay local, including all credential/contact data.
func groupCopyConfirmedFacts(raw json.RawMessage) map[string]any {
	if len(raw) > 16<<10 {
		return nil
	}
	var records map[string]json.RawMessage
	if json.Unmarshal(raw, &records) != nil {
		return nil
	}
	keys := []string{"material", "materials", "brand", "model", "color", "colors",
		"size", "dimensions", "weight", "capacity", "quantity", "package_contents",
		"compatibility", "voltage", "power", "specifications"}
	out := make(map[string]any)
	for _, key := range keys {
		if value := records[key]; len(value) != 0 {
			if values := groupCopyFactValues(value); values != nil {
				out[key] = values
			}
		}
	}
	return out
}

func groupCopyFactValues(raw json.RawMessage) any {
	var items []json.RawMessage
	if len(raw) > 0 && raw[0] == '[' {
		if json.Unmarshal(raw, &items) != nil || len(items) > 20 {
			return nil
		}
		valid := make([]any, 0, len(items))
		for _, item := range items {
			if value := groupCopyFactScalar(item); value != nil {
				valid = append(valid, value)
			}
		}
		if len(valid) == 0 {
			return nil
		}
		return valid
	}
	return groupCopyFactScalar(raw)
}

func groupCopyFactScalar(raw json.RawMessage) any {
	var text string
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &text) == nil {
		if text := aiCopyFact(text, 500); text != "" && !groupCopyPrivateText(text) {
			return text
		}
		return nil
	}
	var number json.Number
	if len(raw) <= 64 && json.Unmarshal(raw, &number) == nil && number != "" {
		return number
	}
	return nil
}

func (a collectionAPI) productGroupAICopy(w http.ResponseWriter, r *http.Request, owner, id string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, 405, "method not allowed")
		return
	}
	var in aiGroupCopyRequest
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writeError(w, 415, "expected application/json")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil || !utf8.Valid(raw) || !strictAICopyJSON(string(raw), &in) {
		writeError(w, 400, "invalid JSON")
		return
	}
	if !in.valid() || (in.Operation == "adopt_batch" && !exactGroupBatchKeys(raw)) {
		writeError(w, 400, "invalid group copy request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	s, err := a.store.ReadProductGroupAI(ctx, owner, id)
	if err != nil {
		writeProductGroupError(w, err)
		return
	}
	if s.Revision != in.Revision {
		writeProductGroupRevisionConflict(w)
		return
	}
	if len(s.Facts.Members) == 0 {
		writeError(w, 422, "同款组没有有效来源")
		return
	}
	members := s.Facts.Members
	if in.Step == "titles" {
		index := slices.IndexFunc(members, func(m collections.ProductGroupSourceInput) bool { return m.ID == in.SourceProductID })
		if index < 0 {
			writeError(w, 404, "商品不在此同款组的有效来源中")
			return
		}
		members = members[index : index+1]
	}
	var saved struct {
		Copy aiGroupCopyCandidates `json:"ai03"`
	}
	if err := json.Unmarshal(s.Candidates, &saved); err != nil {
		writeError(w, 500, "同款组候选暂不可用")
		return
	}
	state := saved.Copy
	if !state.current(s) {
		if in.Operation != "generate" {
			writeProductGroupRevisionConflict(w)
			return
		}
		state = aiGroupCopyCandidates{InputDigest: s.Digest, FactsVersion: s.FactsVersion}
	}
	if in.Step == "translate" && state.englishDigest() == "" {
		writeError(w, 422, "请先生成或保存英文详情，再翻译")
		return
	}

	var output string
	if in.Operation == "generate" {
		var prompt string
		var data any
		switch in.Step {
		case "titles", "english":
			prompt = aiCopyTitlesPrompt
			if in.Step == "english" {
				prompt = aiGroupEnglishPrompt
			}
			data = groupCopyModelInput(s.Facts, members)
		case "translate":
			// Do not translate a redacted copy then certify it with the digest
			// of different text. The user must edit the saved English first.
			if groupCopyPrivateText(state.English.Description) {
				writeError(w, 422, "英文详情含疑似凭据或联系方式，请先人工移除后再翻译")
				return
			}
			prompt = aiCopyTranslationPrompt
			data = map[string]string{"english_description": state.English.Description}
		}
		generator, err := a.aiCore.ResolveTextGenerator(ctx, owner)
		switch {
		case errors.Is(err, errAccountCredentialRebind):
			writeError(w, 409, "账号 AI Key 已失效，请在账号管理重新绑定")
			return
		case errors.Is(err, aicore.ErrNotConfigured):
			writeError(w, 503, "当前账号尚未绑定 AI 服务")
			return
		case err != nil:
			writeError(w, 503, "无法读取当前账号 AI 配置")
			return
		}
		output, err = generator.Generate(ctx, aicore.GenerationRequest{SystemPrompt: prompt, Input: data})
		if r.Context().Err() != nil {
			return
		}
		switch {
		case errors.Is(err, aicore.ErrRateLimited):
			w.Header().Set("Retry-After", "3")
			writeError(w, 429, "AI 请求过于频繁，请稍后手动重试")
			return
		case errors.Is(err, context.DeadlineExceeded):
			writeError(w, 504, "AI 生成超时，已有候选未变更")
			return
		case err != nil || strings.TrimSpace(output) == "":
			writeError(w, 502, "AI 服务暂不可用，已有候选未变更")
			return
		}
	}
	applied := false
	if in.Operation == "adopt_batch" {
		applied = state.adoptBatch(in.Targets, s.Facts.Members)
	} else {
		applied = state.apply(in, output)
	}
	if !applied {
		if in.Operation == "generate" {
			writeError(w, 502, "AI 返回内容不符合要求，已有候选未变更")
		} else {
			writeError(w, 422, "候选内容无效或已过期")
		}
		return
	}
	candidates, err := json.Marshal(state)
	if err != nil {
		writeError(w, 500, "候选保存失败")
		return
	}
	group, err := a.store.SaveProductGroupAI(ctx, owner, id, s, candidates)
	if err != nil {
		writeProductGroupError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"group": group})
}
