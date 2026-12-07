package meli

import (
	"strings"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

// Candidate-only review items. Future task persistence must surface these
// and must not treat an unresolved candidate as publishable.
type importConversionIssue struct {
	Code    string
	Field   string
	Variant int // -1 = product level; otherwise local draft row index
	Values  string
}

func importLanguage(locale string) string {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(locale), "_", "-")) {
	case "en", "en-us", "en-gb":
		return "en"
	case "es", "es-mx", "es-ar", "es-cl", "es-co":
		return "es"
	case "pt", "pt-br":
		return "pt"
	default:
		return ""
	}
}

func importTranslatedLanguage(site string) string {
	switch site {
	case "MLM", "MLA", "MLC", "MCO":
		return "es"
	case "MLB":
		return "pt"
	}
	return ""
}

// Only explicit locale-bound Family names and documented translated_plain_text
// are localized. The ordinary title/description retain unclassified text.
// Do not label source copy as generated from a new English description.
func applyImportLocalizedCopy(f *collections.ListingFields, source ImportSource, aliases []ImportSourceAlias, review *[]importConversionIssue) {
	titles, descriptions := map[string]string{}, map[string]string{}
	titleConflict, descConflict := map[string]bool{}, map[string]bool{}
	add := func(values map[string]string, conflicts map[string]bool, lang, value string) {
		if lang == "" || strings.TrimSpace(value) == "" {
			return
		}
		if prev, ok := values[lang]; ok && prev != value {
			conflicts[lang] = true
		}
		values[lang] = value
	}
	for _, variant := range source.Variants {
		add(titles, titleConflict, importLanguage(variant.UP.Locale), variant.UP.FamilyName)
	}
	for _, alias := range aliases {
		if alias.DescriptionEvidence.Translated != nil {
			add(descriptions, descConflict, importTranslatedLanguage(alias.Item.Site), *alias.DescriptionEvidence.Translated)
		}
	}
	for _, lang := range []string{"en", "es", "pt"} {
		title := collections.LocalizedTitles{English: titles[lang]}.NFC().English
		if titleConflict[lang] || (lang != "en" && utf8.RuneCountInString(title) > collections.LocalizedTitleLimit) ||
			utf8.RuneCountInString(title) > 500 {
			*review = append(*review, importConversionIssue{Code: "localized_title_review", Field: lang, Variant: -1})
			title = ""
		}
		desc := descriptions[lang]
		if descConflict[lang] || utf8.RuneCountInString(desc) > 20000 || !collections.IsPlainListingText(desc) {
			*review = append(*review, importConversionIssue{Code: "localized_description_review", Field: lang, Variant: -1})
			desc = ""
		}
		switch lang {
		case "en":
			f.Titles.English = title
		case "es":
			f.Titles.Spanish = title
		case "pt":
			f.Titles.Portuguese = title
		}
		if desc != "" {
			if f.Descriptions == nil {
				f.Descriptions = &collections.LocalizedDescriptions{}
			}
			switch lang {
			case "en":
				f.Descriptions.English = desc
			case "es":
				f.Descriptions.Spanish = desc
			case "pt":
				f.Descriptions.Portuguese = desc
			}
		}
	}
}

func validImportGTIN(value string) bool {
	switch len(value) {
	case 8, 12, 13, 14:
	default:
		return false
	}
	sum := 0
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
		n := int(value[i] - '0')
		if (len(value)-i)%2 == 0 {
			n *= 3
		}
		sum += n
	}
	return sum%10 == 0
}
