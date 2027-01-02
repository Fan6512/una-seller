package collections

import (
	"encoding/json"
	"strings"
)

// The marketplace of the collected source supplies the initial draft locale;
// it does not certify the language or authorize publication. Do not translate.
func collectedLocale(platform, site string) string {
	switch {
	case platform == "amazon" && site == "US":
		return "en"
	case platform == "mercadolibre" && (site == "MLA" || site == "MLM"):
		return "es"
	case platform == "mercadolibre" && site == "MLB":
		return "pt"
	}
	return ""
}

func seedLocaleText(locale, text string) LocalizedTitles {
	switch locale {
	case "en":
		return LocalizedTitles{English: text}
	case "es":
		return LocalizedTitles{Spanish: text}
	case "pt":
		return LocalizedTitles{Portuguese: text}
	}
	return LocalizedTitles{}
}

// Only Promote's new-row path calls this. Existing saved locale objects and
// explicit empty lists are authoritative, even when all their fields are empty.
// Legacy edited text remains untouched rather than guessing its language.
func seedCollectedListingCopy(fields *ListingFields, payload []byte, platform, site, title string, description *string, rawPoints []byte, revision int64, draftTitle, draftDescription string) error {
	var present map[string]json.RawMessage
	if err := json.Unmarshal(payload, &present); err != nil {
		return err
	}
	locale := collectedLocale(platform, site)
	if locale != "" {
		if _, exists := present["titles"]; !exists && (revision == 0 || draftTitle == title) && validListingTitle(title) && IsPlainListingText(title) {
			fields.Titles = seedLocaleText(locale, title).NFC()
		}
		if _, exists := present["descriptions"]; !exists && fields.Descriptions == nil && description != nil &&
			(revision == 0 || draftDescription == *description) && strings.TrimSpace(*description) != "" &&
			validListingText(*description, 20000) && IsPlainListingText(*description) {
			copy := seedLocaleText(locale, *description).NFC()
			fields.Descriptions = &copy
		}
	}
	if fields.BulletPoints == nil {
		var points []string
		if err := json.Unmarshal(rawPoints, &points); err != nil {
			return err
		}
		// An invalid source set is never silently shortened or reformatted.
		// Keep it in the immutable source snapshot; let the user prepare draft copy.
		fields.BulletPoints = []string{}
		if len(points) <= 20 {
			valid := true
			for _, point := range points {
				if !validListingText(point, 500) || !IsPlainListingText(point) {
					valid = false
					break
				}
			}
			if valid && len(points) > 0 {
				fields.BulletPoints = points
			}
		}
	}
	return nil
}
