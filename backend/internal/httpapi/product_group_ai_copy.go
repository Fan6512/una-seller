package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/aicore"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"golang.org/x/text/unicode/norm"
)

type productGroupAICopyRequest struct {
	Operation           string `json:"operation"`
	MemberID            string `json:"member_id,omitempty"`
	ExpectedInputDigest string `json:"expected_input_digest"`
	ExpectedFactsVersion int64 `json:"expected_facts_version"`
}

type productGroupAIEnglish struct {
	Description string `json:"description"`
}

type productGroupAICandidateState struct {
	InputDigest   string                    `json:"input_digest"`
	FactsVersion  int64                     `json:"facts_version"`
	MemberTitles  map[string]aiCopyTitles   `json:"member_titles"`
	GroupEnglish  *productGroupAIEnglish    `json:"group_english"`
	GroupTranslations *aiCopyTranslation   `json:"group_translations"`
}

const productGroupAITitlesPrompt = aiCopyGrounding + `Generate one buyer-facing title set for the specified member of a same-product group.
Use that member's own source facts and the group's confirmed common facts. Keep member-specific options accurate.
Independently optimize English, Mexican Spanish and Brazilian Portuguese; do not translate the English title word for word.
Lead with the product type and core keyword. Aim for 45–55 Unicode characters in English; Spanish and Portuguese must each be at most 60 characters including spaces and punctuation.
Do not include seller SKU unless it is the actual model name. Return exactly {"titles":{"en":"","es":"","pt":""}} and no other fields.`

const productGroupAIEnglishPrompt = aiCopyGrounding + `Write one complete English buyer-facing product description for the same product represented by all active members.
Use only facts supported by the group facts and source members. Include only attributes common to the group; do not turn variant differences into universal claims.
Use ordinary paragraphs and plain text. Do not output titles, bullet points, selling_points, missing_facts, headings, or marketing promises.
Return exactly {"description":""}.`

func parseProductGroupAIEnglish(content string) (productGroupAIEnglish, bool) {
	var output productGroupAIEnglish
	if !strictAICopyJSON(content, &output) {
		return output, false
	}
	output.Description = norm.NFC.String(output.Description)
	return output, validAICopyText(output.Description, 20000, true)
}

func safeGroupAICopyText(value string, limit int, multiline bool) string {
	value = norm.NFC.String(strings.TrimSpace(value))
	if !validAICopyText(value, limit, multiline) {
		return ""
	}
	return value
}

func groupAICopyMemberData(member collections.ProductGroupAIMember) map[string]any {
	return map[string]any{
		"source_title": safeGroupAICopyText(member.SourceTitle, 500, false),
		"description": safeGroupAICopyText(member.Description, 20000, true),
		"bullet_points": safeGroupAICopyBullets(member.BulletPoints),
	}
}

func hasGroupAICopyMemberFacts(data map[string]any) bool {
	if title, _ := data["source_title"].(string); title != "" {
		return true
	}
	if description, _ := data["description"].(string); description != "" {
		return true
	}
	bullets, _ := data["bullet_points"].([]string)
	return len(bullets) > 0
}

func hasGroupAICopySharedFacts(group collections.ProductGroup) bool {
	return safeGroupAICopyText(group.ProcurementRawText, 20000, true) != "" ||
		(len(group.ProcurementConfirmedFacts) > 2 && string(group.ProcurementConfirmedFacts) != "null")
}

func (a collectionAPI) productGroupAICopy(w http.ResponseWriter, r *http.Request, owner, groupID string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	if a.aiCore == nil {
		writeError(w, http.StatusServiceUnavailable, "当前账号尚未配置 AI 文案服务")
		return
	}
	var input productGroupAICopyRequest
	if !decodeStrictJSON(w, r.WithContext(ctx), &input, 4<<10) {
		return
	}
	if input.ExpectedFactsVersion < 1 || len(input.ExpectedInputDigest) != 64 {
		writeError(w, http.StatusBadRequest, "invalid group AI input version")
		return
	}
	switch input.Operation {
	case collections.ProductGroupAIStepMemberTitles:
		if !collections.ValidUserID(input.MemberID) {
			writeError(w, http.StatusBadRequest, "member_id required")
			return
		}
	case collections.ProductGroupAIStepGroupEnglish, collections.ProductGroupAIStepGroupTranslations:
		if input.MemberID != "" {
			writeError(w, http.StatusBadRequest, "member_id is not valid for this operation")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid group AI operation")
		return
	}

	groupInput, err := a.store.GetProductGroupAIInput(ctx, owner, groupID)
	if errors.Is(err, collections.ErrNotFound) {
		writeError(w, http.StatusNotFound, "product group not found")
		return
	}
	if errors.Is(err, collections.ErrProductGroupInvalid) {
		writeError(w, http.StatusConflict, "同款组需要至少 3 个有效来源才能生成 AI 文案")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "同款组资料暂时不可用")
		return
	}
	if groupInput.Group.InputDigest != input.ExpectedInputDigest ||
		groupInput.Group.FactsVersion != input.ExpectedFactsVersion {
		writeProductGroupRevisionConflict(w)
		return
	}

	var prompt string
	var data any
	switch input.Operation {
	case collections.ProductGroupAIStepMemberTitles:
		var selected *collections.ProductGroupAIMember
		for i := range groupInput.Members {
			if groupInput.Members[i].ID == input.MemberID {
				selected = &groupInput.Members[i]
				break
			}
		}
		if selected == nil {
			writeError(w, http.StatusNotFound, "active group member not found")
			return
		}
		member := groupAICopyMemberData(*selected)
		if !hasGroupAICopyMemberFacts(member) && !hasGroupAICopySharedFacts(groupInput.Group) {
			writeError(w, http.StatusUnprocessableEntity, "请先补充可用于生成的商品标题、详情或确认属性")
			return
		}
		data = map[string]any{
			"group_name": safeGroupAICopyText(groupInput.Group.Name, 120, false),
			"procurement_notes": safeGroupAICopyText(groupInput.Group.ProcurementRawText, 20000, true),
			"confirmed_facts": groupInput.Group.ProcurementConfirmedFacts,
			"member": member,
		}
		prompt = productGroupAITitlesPrompt
	case collections.ProductGroupAIStepGroupEnglish:
		members := make([]map[string]any, 0, len(groupInput.Members))
		hasMemberFacts := false
		for _, member := range groupInput.Members {
			facts := groupAICopyMemberData(member)
			hasMemberFacts = hasMemberFacts || hasGroupAICopyMemberFacts(facts)
			members = append(members, facts)
		}
		if !hasMemberFacts && !hasGroupAICopySharedFacts(groupInput.Group) {
			writeError(w, http.StatusUnprocessableEntity, "请先补充可用于生成的商品标题、详情或确认属性")
			return
		}
		data = map[string]any{
			"group_name": safeGroupAICopyText(groupInput.Group.Name, 120, false),
			"procurement_notes": safeGroupAICopyText(groupInput.Group.ProcurementRawText, 20000, true),
			"confirmed_facts": groupInput.Group.ProcurementConfirmedFacts,
			"members": members,
		}
		prompt = productGroupAIEnglishPrompt
	case collections.ProductGroupAIStepGroupTranslations:
		var candidates productGroupAICandidateState
		if err = json.Unmarshal(groupInput.Group.Candidates, &candidates); err != nil ||
			candidates.InputDigest != input.ExpectedInputDigest ||
			candidates.FactsVersion != input.ExpectedFactsVersion ||
			candidates.GroupEnglish == nil ||
			!validAICopyText(candidates.GroupEnglish.Description, 20000, true) {
			writeError(w, http.StatusConflict, "请先为当前同款组生成英文详情")
			return
		}
		data = map[string]string{"english_description": candidates.GroupEnglish.Description}
		prompt = aiCopyTranslationPrompt
	}

	content, err := a.aiCore.Generate(ctx, owner, aicore.GenerationRequest{SystemPrompt: prompt, Input: data})
	if errors.Is(err, errAccountCredentialRebind) {
		writeError(w, http.StatusConflict, "账号 AI Key 已失效，请进入账号管理重新绑定")
		return
	}
	if errors.Is(err, aicore.ErrNotConfigured) {
		writeError(w, http.StatusServiceUnavailable, "当前账号尚未绑定 AI 服务")
		return
	}
	if errors.Is(err, aicore.ErrRateLimited) {
		w.Header().Set("Retry-After", "3")
		writeError(w, http.StatusTooManyRequests, "AI 文案正在生成或请求过于频繁，请稍后重试")
		return
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		writeError(w, http.StatusGatewayTimeout, "AI 文案生成超时，请重试")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "AI 文案暂时不可用，请稍后重试")
		return
	}

	var candidate json.RawMessage
	switch input.Operation {
	case collections.ProductGroupAIStepMemberTitles:
		output, ok := parseAICopyTitles(content)
		if !ok {
			writeError(w, http.StatusBadGateway, "AI 标题返回内容无效，请重试")
			return
		}
		candidate, err = json.Marshal(output)
	case collections.ProductGroupAIStepGroupEnglish:
		output, ok := parseProductGroupAIEnglish(content)
		if !ok {
			writeError(w, http.StatusBadGateway, "AI 英文详情未通过纯文本或内容安全校验，请重试")
			return
		}
		candidate, err = json.Marshal(output)
	case collections.ProductGroupAIStepGroupTranslations:
		var source productGroupAICandidateState
		_ = json.Unmarshal(groupInput.Group.Candidates, &source)
		output, ok := parseAICopyTranslation(content, source.GroupEnglish.Description)
		if !ok {
			writeError(w, http.StatusBadGateway, "AI 西语/葡语详情未通过事实、数字或段落校验，请重试")
			return
		}
		candidate, err = json.Marshal(output)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "AI 候选保存失败")
		return
	}
	updated, err := a.store.SaveProductGroupAICandidate(ctx, owner, groupID,
		input.ExpectedInputDigest, input.ExpectedFactsVersion, input.Operation, input.MemberID, candidate)
	if errors.Is(err, collections.ErrProductGroupConflict) {
		writeProductGroupRevisionConflict(w)
		return
	}
	if errors.Is(err, collections.ErrNotFound) {
		writeError(w, http.StatusNotFound, "同款组或有效来源已变化")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "AI 候选保存失败，请刷新同款组核实")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"group": updated, "operation": input.Operation})
}

func safeGroupAICopyBullets(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if text := safeGroupAICopyText(value, 500, false); text != "" {
			result = append(result, text)
		}
		if len(result) == 20 {
			break
		}
	}
	return result
}
