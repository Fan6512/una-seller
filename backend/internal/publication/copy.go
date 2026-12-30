package publication

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type TitleMode string

const (
	PlatformAuto TitleMode = "platform_auto"
	Localized    TitleMode = "localized"
)

// LocalizedText comes from server-loaded, NFC-normalized saved listing fields.
// No translation or language detection is performed during publication.
type LocalizedText struct {
	English, Spanish, Portuguese string
}

type Copy struct {
	Mode                            TitleMode
	FamilyName, Description         string
	SiteFamilyName, SiteDescription string
}

// SelectCopy maps a confirmed user choice and saved copy to one destination.
// Missing localized titles are errors, not permission to fall back to English.
// A missing localized description means no description override, independently
// of the title choice; the caller must show this choice before submission.
func SelectCopy(site string, mode TitleMode, titles, descriptions LocalizedText) (Copy, error) {
	c := Copy{Mode: mode, FamilyName: titles.English, Description: descriptions.English}
	if !sitePattern.MatchString(site) {
		return Copy{}, fmt.Errorf("unsupported copy destination")
	}
	if mode == Localized {
		c.SiteFamilyName, c.SiteDescription = titles.Spanish, descriptions.Spanish
		if site == "MLB" {
			c.SiteFamilyName, c.SiteDescription = titles.Portuguese, descriptions.Portuguese
		}
	}
	if err := c.validate(); err != nil {
		return Copy{}, err
	}
	return c, nil
}

func titleOK(s string, max int) bool {
	return textOK(s, max) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// ValidateEnglishCopy is the target-independent publication copy requirement.
func ValidateEnglishCopy(title, description string) error {
	if n := utf8.RuneCountInString(title); n > 500 {
		return fmt.Errorf("英文家族名称已达 %d 字，最多 500 字", n)
	}
	if n := utf8.RuneCountInString(description); n > 20000 {
		return fmt.Errorf("英文描述已达 %d 字，最多 20000 字", n)
	}
	if !titleOK(title, 500) || !textOK(description, 20000) {
		return fmt.Errorf("请填写有效的英文家族名称和描述")
	}
	return nil
}

func (c Copy) validate() error {
	if err := c.ValidateCategoryLimits(60, 20000); err != nil {
		return err
	}
	if err := ValidateEnglishCopy(c.FamilyName, c.Description); err != nil {
		return err
	}
	switch c.Mode {
	case PlatformAuto:
		if c.SiteFamilyName != "" || c.SiteDescription != "" {
			return fmt.Errorf("automatic copy must not include site overrides")
		}
	case Localized:
		if !titleOK(c.SiteFamilyName, 60) {
			return fmt.Errorf("请填写有效的站点标题")
		}
		if c.SiteDescription != "" && !textOK(c.SiteDescription, 20000) {
			return fmt.Errorf("站点描述包含无效字符")
		}
	default:
		return fmt.Errorf("publication title mode must be explicitly selected")
	}
	return nil
}

func (c Copy) ValidateCategoryLimits(title, description int) error {
	if title <= 0 || description <= 0 {
		return fmt.Errorf("无法核实类目的标题和描述长度限制")
	}
	if n := utf8.RuneCountInString(c.FamilyName); n > title {
		return fmt.Errorf("英文家族名称已达 %d 字，最多 %d 字", n, title)
	}
	if n := utf8.RuneCountInString(c.SiteFamilyName); n > title {
		return fmt.Errorf("站点标题已达 %d 字，最多 %d 字", n, title)
	}
	if n := utf8.RuneCountInString(c.Description); n > description {
		return fmt.Errorf("英文描述已达 %d 字，类目最多允许 %d 字", n, description)
	}
	if n := utf8.RuneCountInString(c.SiteDescription); n > description {
		return fmt.Errorf("站点描述已达 %d 字，类目最多允许 %d 字", n, description)
	}
	return nil
}
