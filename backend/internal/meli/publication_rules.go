package meli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/jackc/pgx/v5"
)

type PublicationAffixes struct {
	Prefix   string `json:"prefix"`
	Suffix   string `json:"suffix"`
	PrefixOn bool   `json:"prefix_on"`
	SuffixOn bool   `json:"suffix_on"`
}
type PublicationCopyRules struct {
	Title      PublicationAffixes `json:"title"`
	English    PublicationAffixes `json:"en"`
	Spanish    PublicationAffixes `json:"es"`
	Portuguese PublicationAffixes `json:"pt"`
	Replace    bool               `json:"replace"`
	Find       string             `json:"find"`
	With       string             `json:"with"`
	TitleOnly  bool               `json:"title_only"`
}
type StorePublicationRules struct {
	Revision int64                 `json:"revision"`
	Rules    *PublicationCopyRules `json:"rules"`
}

func (p StorePublicationRules) Valid() bool {
	r := p.Rules
	if p.Revision < 0 || r == nil || (r.Replace && strings.TrimSpace(r.Find) == "") {
		return false
	}
	for _, s := range []string{r.Find, r.With, r.Title.Prefix, r.Title.Suffix} {
		if utf8.RuneCountInString(s) > 60 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return false
		}
	}
	for _, a := range []PublicationAffixes{r.Title, r.English, r.Spanish, r.Portuguese} {
		if a.PrefixOn && strings.TrimSpace(a.Prefix) == "" || a.SuffixOn && strings.TrimSpace(a.Suffix) == "" {
			return false
		}
		for _, s := range []string{a.Prefix, a.Suffix} {
			if utf8.RuneCountInString(s) > 1000 || strings.IndexFunc(s, func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\r' && c != '\t' }) >= 0 {
				return false
			}
		}
	}
	return true
}

// The store row is also locked at creation reservation. A concurrent editor
// cannot change the confirmed rules between the revision check and reservation.
func (s *Service) PublicationRules(ctx context.Context, owner, store string, change *StorePublicationRules) (StorePublicationRules, error) {
	var result StorePublicationRules
	const scope = " WHERE owner_user_id=$1::uuid AND id=$2::uuid AND marketplaces_status='verified' AND status='connected'"
	const fields = " publication_rules_revision,publication_rules"
	var row pgx.Row
	if change == nil {
		row = s.db.QueryRow(ctx, "SELECT"+fields+" FROM app.meli_store_connections"+scope, owner, store)
	} else {
		if !change.Valid() {
			return result, ErrPublicationConflict
		}
		row = s.db.QueryRow(ctx, "UPDATE app.meli_store_connections SET publication_rules=$3::jsonb, publication_rules_revision=publication_rules_revision+1"+scope+" AND publication_rules_revision=$4 RETURNING"+fields, owner, store, change.Rules, change.Revision)
	}
	err := row.Scan(&result.Revision, &result.Rules)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrPublicationConflict
	}
	return result, err
}

func (r PublicationCopyRules) apply(f collections.ListingFields, in PublicationConfirmation) (collections.ListingFields, error) {
	invalid := func(message string) (collections.ListingFields, error) {
		return f, PublicationInputError{errors.New(message)}
	}
	if q := in.Stock; q != nil {
		if *q < 0 || *q > 2147483647 {
			return invalid("替换库存必须是非负整数")
		}
		f.AvailableQuantity = q
		if f.Variants != nil {
			rows := slices.Clone(*f.Variants)
			for i := range rows {
				rows[i].AvailableQuantity = q
			}
			f.Variants = &rows
		}
	}
	if in.Brand != nil {
		brand := strings.TrimSpace(*in.Brand)
		if brand == "" || utf8.RuneCountInString(brand) > 255 || strings.IndexFunc(brand, unicode.IsControl) >= 0 {
			return invalid("请填写有效的真实品牌")
		}
		var attrs []collections.ListingCategoryAttribute
		if f.CategoryAttributes != nil {
			for _, a := range *f.CategoryAttributes {
				if a.ID != "BRAND" || a.CategoryID != f.CategoryID {
					attrs = append(attrs, a)
				}
			}
		}
		f.Brand = brand
		attrs = append(attrs, collections.ListingCategoryAttribute{CategoryID: f.CategoryID, ID: "BRAND", Value: brand})
		f.CategoryAttributes = &attrs
	}
	transform := func(s string, a PublicationAffixes, title bool) string {
		if strings.TrimSpace(s) == "" {
			return s
		}
		if r.Replace && (title || !r.TitleOnly) {
			s = strings.ReplaceAll(s, r.Find, r.With)
		}
		if strings.TrimSpace(s) == "" {
			return ""
		}
		sep := "\n"
		if title {
			sep = " "
		}
		if a.PrefixOn {
			s = strings.TrimSpace(a.Prefix) + sep + strings.TrimSpace(s)
		}
		if a.SuffixOn {
			s = strings.TrimSpace(s) + sep + strings.TrimSpace(a.Suffix)
		}
		return s
	}
	f.Titles.English = transform(f.Titles.English, r.Title, true)
	f.Titles.Spanish = transform(f.Titles.Spanish, r.Title, true)
	f.Titles.Portuguese = transform(f.Titles.Portuguese, r.Title, true)
	if f.Descriptions != nil {
		d := *f.Descriptions
		d.English = transform(d.English, r.English, false)
		d.Spanish = transform(d.Spanish, r.Spanish, false)
		d.Portuguese = transform(d.Portuguese, r.Portuguese, false)
		f.Descriptions = &d
	}
	return f, nil
}
