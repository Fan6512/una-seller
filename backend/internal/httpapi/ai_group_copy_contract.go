package httpapi

import (
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Group copy is a separate business contract; existing single-product AI copy
// still supports selling points and must not change as part of AI-03.
const aiGroupEnglishPrompt = aiCopyGrounding + `Write one complete English product description for the same product group.
Use the confirmed shared product facts and consistent source evidence only. Do not combine incompatible variant-specific claims into shared copy. When facts conflict, omit the uncertain claim and list it in missing_facts.
Use ordinary paragraphs, not separate selling points or bullet lists.
Return exactly one JSON object: {"description":"","missing_facts":[]}`

type aiGroupEnglish struct {
	Description  string   `json:"description"`
	MissingFacts []string `json:"missing_facts"`
}

func parseAIGroupEnglish(content string) (aiGroupEnglish, bool) {
	var result aiGroupEnglish
	if !strictAICopyJSON(content, &result) {
		return result, false
	}
	result.Description = norm.NFC.String(result.Description)
	return result, validAICopyText(result.Description, 20000, true) &&
		validateAICopyList(result.MissingFacts, 0, 20, 120)
}

// AI-03 uses the same independent localized title prompt, but a buyer-facing
// candidate must fit the two marketplace limits before it can be persisted.
func parseAIGroupTitles(content string) (aiCopyTitles, bool) {
	result, ok := parseAICopyTitles(content)
	return result, ok && utf8.RuneCountInString(result.Titles.Spanish) <= 60 &&
		utf8.RuneCountInString(result.Titles.Portuguese) <= 60
}
