package meli

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

var ErrImportConversionReview = errors.New("import product data requires review")

// Internal conversion candidate only. Source retains the verified raw site
// price, descriptions, pictures and attributes for subsequent review and
// asset import. Never persist or serialize this whole candidate. Only Product
// is the independent draft; source IDs are transient read coordinates.
// Remote URLs are not independent assets.
type importProductCandidate struct {
	Product    collections.OwnProduct
	Source     ImportSource
	VariantIDs []string // transient read coordinates aligned with draft variants
	Images     []importImageSlot
	Review     []importConversionIssue
}

// Read only the selected authorized source. No historical identity claims or writes.
func (s *Service) readImportProductCandidate(ctx context.Context, owner, store string, scope ListingScope, itemID string) (importProductCandidate, error) {
	source, err := s.ReadImportSource(ctx, owner, store, scope, itemID)
	if err != nil {
		return importProductCandidate{}, err
	}
	return projectImportProduct(source)
}

// Internal segmented candidate entry. A non-nil checkpoint is not a
// product and cannot be committed; the caller persists it in the copy task.
func (s *Service) readImportProductSegment(ctx context.Context, owner, store string, scope ListingScope, itemID string, checkpoint []byte) (importProductCandidate, []byte, error) {
	source, next, err := s.readSelectedImportSegment(ctx, owner, store, scope, itemID, checkpoint)
	if err != nil {
		return importProductCandidate{}, next, err
	}
	candidate, err := projectImportProduct(source)
	return candidate, nil, err
}

// Pure projection of an already verified source read, not a public input validator.
func projectImportProduct(source ImportSource) (importProductCandidate, error) {
	if !collections.ValidUserID(source.Key.Owner) || !sellerID.MatchString(source.Key.Merchant) {
		return importProductCandidate{}, ErrImportConversionReview
	}
	switch source.Key.Model {
	case "legacy":
		if source.Legacy == nil || source.Legacy.ID != source.Key.ID ||
			!strings.HasPrefix(source.Key.ID, "CBT") || !listingID.MatchString(source.Key.ID) ||
			source.Legacy.Site != "CBT" || source.Legacy.Seller.String() != source.Key.Merchant ||
			len(source.Aliases) == 0 || len(source.Variants) != 0 {
			return importProductCandidate{}, ErrImportConversionReview
		}
	case "up":
		if source.Legacy != nil || len(source.Aliases) != 0 || !sellerID.MatchString(source.Key.ID) ||
			len(source.Variants) == 0 || len(source.Variants) > 100 {
			return importProductCandidate{}, ErrImportConversionReview
		}
		for _, v := range source.Variants {
			if !importUPID.MatchString(v.UP.ID) || v.UP.Seller.String() != source.Key.Merchant ||
				v.UP.Family.String() != source.Key.ID || len(v.Parents) == 0 || len(v.Aliases) == 0 {
				return importProductCandidate{}, ErrImportConversionReview
			}
			for _, parent := range v.Parents {
				if parent.Site != "CBT" || parent.Seller.String() != source.Key.Merchant ||
					!strings.HasPrefix(parent.ID, "CBT") || !listingID.MatchString(parent.ID) {
					return importProductCandidate{}, ErrImportConversionReview
				}
			}
		}
	default:
		return importProductCandidate{}, ErrImportConversionReview
	}
	// Clone the observation so candidate edits cannot mutate source evidence.
	raw, err := json.Marshal(source)
	if err != nil {
		return importProductCandidate{}, err
	}
	var cloned ImportSource
	if err := json.Unmarshal(raw, &cloned); err != nil {
		return importProductCandidate{}, err
	}
	// The verified mapping is private evidence, intentionally absent from JSON.
	for i, variant := range source.Variants {
		for j, alias := range variant.Aliases {
			cloned.Variants[i].Aliases[j].identityLink = alias.identityLink
		}
	}
	source = cloned

	var aliases []ImportSourceAlias
	category := ""
	setCategory := func(value string) bool {
		if value == "" {
			return true
		}
		if !cbtCategoryID.MatchString(value) || (category != "" && category != value) {
			return false
		}
		category = value
		return true
	}
	var parentAttributes []importProductAttribute
	var parentSKU string
	var rows []importConversionVariant
	if source.Key.Model == "legacy" {
		aliases = source.Aliases
		if !setCategory(source.Legacy.Category) {
			return importProductCandidate{}, ErrImportConversionReview
		}
		parentAttributes, err = importProductAttributes(source.Legacy.Attributes)
		if err != nil {
			return importProductCandidate{}, err
		}
		var variants []struct {
			ID         json.Number     `json:"id"`
			SKU        *string         `json:"seller_custom_field"`
			Attributes json.RawMessage `json:"attributes"`
			Options    json.RawMessage `json:"attribute_combinations"`
		}
		// An explicit empty array is a verified single-spec product. Missing
		// or null variation evidence must not silently erase its SKU rows.
		if err := json.Unmarshal(source.Legacy.Variations, &variants); err != nil || variants == nil {
			return importProductCandidate{}, ErrImportConversionReview
		}
		if len(source.Legacy.SKU) > 0 {
			var sku *string
			if err := json.Unmarshal(source.Legacy.SKU, &sku); err != nil {
				return importProductCandidate{}, ErrImportConversionReview
			}
			if sku != nil {
				parentSKU = *sku
			}
		}
		for _, variant := range variants {
			if !sellerID.MatchString(variant.ID.String()) {
				return importProductCandidate{}, ErrImportConversionReview
			}
			options, err := importProductAttributes(variant.Options)
			if err != nil {
				return importProductCandidate{}, err
			}
			attributes, err := importProductAttributes(variant.Attributes)
			if err != nil {
				return importProductCandidate{}, err
			}
			attrs, err := mergeImportProductAttributes(options, attributes)
			if err != nil {
				return importProductCandidate{}, err
			}
			sku := ""
			if variant.SKU != nil {
				sku = *variant.SKU
			}
			rows = append(rows, importConversionVariant{variant.ID.String(), sku, attrs})
		}
	} else {
		for _, variant := range source.Variants {
			aliases = append(aliases, variant.Aliases...)
			if !setCategory(variant.UP.Category) {
				return importProductCandidate{}, ErrImportConversionReview
			}
			for _, parent := range variant.Parents {
				if !setCategory(parent.Category) {
					return importProductCandidate{}, ErrImportConversionReview
				}
			}
			attrs, err := importProductAttributes(variant.UP.Attributes)
			if err != nil {
				return importProductCandidate{}, err
			}
			byID, err := mergeImportProductAttributes(attrs)
			if err != nil {
				return importProductCandidate{}, err
			}
			for _, parent := range variant.Parents {
				attrs, err := importProductAttributes(parent.Attributes)
				if err != nil {
					return importProductCandidate{}, err
				}
				for _, attr := range attrs {
					if previous, ok := byID[attr.ID]; ok {
						if isPackagePublicationAttribute(attr.ID) {
							a, errA := importPackageMetric(previous)
							b, errB := importPackageMetric(attr)
							if errA != nil || errB != nil || a != b {
								return importProductCandidate{}, ErrImportConversionReview
							}
						} else if previous != attr {
							// Both are verified global product facts. Do not
							// choose an arbitrary conflicting value.
							return importProductCandidate{}, ErrImportConversionReview
						}
					} else {
						byID[attr.ID] = attr
					}
				}
			}
			sku := ""
			for _, parent := range variant.Parents {
				if len(parent.SKU) == 0 {
					continue
				}
				var observed *string
				if err := json.Unmarshal(parent.SKU, &observed); err != nil {
					return importProductCandidate{}, ErrImportConversionReview
				}
				if observed != nil && *observed != "" {
					if sku != "" && sku != *observed {
						return importProductCandidate{}, ErrImportConversionReview
					}
					sku = *observed
				}
			}
			rows = append(rows, importConversionVariant{variant.UP.ID, sku, byID})
		}
	}
	// Deterministic representative: use an actual site permalink and its
	// title/description together. Never manufacture a URL or assume a locale.
	slices.SortFunc(aliases, func(a, b ImportSourceAlias) int { return strings.Compare(a.Item.ID, b.Item.ID) })
	var chosen *ImportSourceAlias
	for i := range aliases {
		a := &aliases[i]
		if validImportPermalink(a.Item.Site, a.Item.Permalink) && strings.TrimSpace(a.Item.Title) != "" {
			chosen = a
			break
		}
	}
	if chosen == nil {
		return importProductCandidate{}, ErrImportConversionReview
	}
	f := collections.ListingFields{
		CategoryID: category, BulletPoints: []string{}, Attributes: []collections.ListingAttribute{},
	}
	if err := applyImportPackageFields(&f, parentAttributes, rows); err != nil {
		return importProductCandidate{}, err
	}
	f.SellerSKU = parentSKU
	review := []importConversionIssue{}
	applyImportLocalizedCopy(&f, source, aliases, &review)
	// Keep the original representative text even if its locale is unknown.
	p := collections.OwnProduct{
		SourcePlatform: "mercadolibre", SourceSite: chosen.Item.Site,
		SourceURL: chosen.Item.Permalink, SourceTitle: chosen.Item.Title,
		Title: chosen.Item.Title, Description: chosen.Description,
		BulletPoints: []string{}, Images: []collections.Image{}, Variants: []collections.Variant{},
	}
	if category != "" {
		p.Category = &category
	}
	// Keep identical UP attributes at product level; the remaining values
	// are editable variant facts. Their official publication hierarchy must
	// be checked against category rules before marking the draft publishable.
	slices.SortFunc(rows, func(a, b importConversionVariant) int { return strings.Compare(a.id, b.id) })
	if len(rows) > 100 {
		return importProductCandidate{}, ErrImportConversionReview
	}
	if source.Key.Model == "up" && len(rows) != 0 {
		common := maps.Clone(rows[0].attrs)
		for _, row := range rows[1:] {
			for id, attr := range common {
				if other, ok := row.attrs[id]; !ok || other != attr {
					delete(common, id)
				}
			}
		}
		for id, attr := range common {
			if id != "SELLER_SKU" && id != "SIZE_GRID_ROW_ID" {
				parentAttributes = append(parentAttributes, attr)
				for i := range rows {
					delete(rows[i].attrs, id)
				}
			}
		}
	}
	slices.SortFunc(parentAttributes, func(a, b importProductAttribute) int { return strings.Compare(a.ID, b.ID) })
	categoryAttrs := []collections.ListingCategoryAttribute{}
	for _, attr := range parentAttributes {
		if attr.Multi != "" || attr.Value == "" {
			review = append(review, importConversionIssue{Code: "attribute_requires_review", Field: attr.ID, Variant: -1, Values: attr.Multi})
			continue
		}
		if attr.ID == "SELLER_SKU" {
			if f.SellerSKU != "" && f.SellerSKU != attr.Value {
				return importProductCandidate{}, ErrImportConversionReview
			}
			f.SellerSKU = attr.Value
			continue
		}
		if isPackagePublicationAttribute(attr.ID) {
			// Already mapped to the one dedicated package input.
			continue
		}
		// Populate the existing workbench basics without losing the official
		// value ID. Category rule validation remains a publication concern.
		switch attr.ID {
		case "BRAND":
			f.Brand = attr.Value
		case "MODEL":
			f.Model = attr.Value
		case "GTIN":
			if validImportGTIN(attr.Value) {
				f.GTIN = attr.Value
			}
		}
		if category != "" {
			categoryAttrs = append(categoryAttrs, attr.categoryField(category))
		} else {
			review = append(review, importConversionIssue{Code: "category_missing", Field: attr.ID, Variant: -1})
		}
	}
	f.CategoryAttributes = &categoryAttrs
	variants := []collections.ListingVariant{}
	ids := []string{}
	for _, row := range rows {
		if slices.Contains(ids, row.id) {
			return importProductCandidate{}, ErrImportConversionReview
		}
		sku := row.sku
		if attr, ok := row.attrs["SELLER_SKU"]; ok {
			if attr.Multi != "" || attr.Value == "" {
				return importProductCandidate{}, ErrImportConversionReview
			}
			if sku != "" && sku != attr.Value {
				return importProductCandidate{}, ErrImportConversionReview
			}
			sku = attr.Value
		}
		attrs := map[string]string{}
		official := []collections.ListingCategoryAttribute{}
		keys := slices.Sorted(maps.Keys(row.attrs))
		for _, id := range keys {
			attr := row.attrs[id]
			if attr.Multi != "" || attr.Value == "" {
				review = append(review, importConversionIssue{Code: "attribute_requires_review", Field: attr.ID, Variant: len(ids), Values: attr.Multi})
				continue
			}
			if id == "SELLER_SKU" || isPackagePublicationAttribute(id) {
				continue
			}
			attrs[id] = attr.Value
			if category != "" {
				official = append(official, attr.categoryField(category))
			} else {
				review = append(review, importConversionIssue{Code: "category_missing", Field: attr.ID, Variant: len(ids)})
			}
		}
		variants = append(variants, collections.ListingVariant{
			SellerSKU: sku, Attributes: attrs, ImageURLs: []string{}, CategoryAttributes: &official,
		})
		p.Variants = append(p.Variants, collections.Variant{Attributes: maps.Clone(attrs), ImageURLs: []string{}})
		ids = append(ids, row.id)
	}
	f.Variants = &variants
	p.ListingFields = f
	if utf8.RuneCountInString(p.Title) > 500 || utf8.RuneCountInString(p.Description) > 20000 ||
		!collections.IsPlainListingText(p.Description) || f.Validate() != nil {
		return importProductCandidate{}, ErrImportConversionReview
	}
	images, imageReview, err := planImportImages(source, *chosen, ids)
	if err != nil {
		return importProductCandidate{}, err
	}
	review = append(review, imageReview...)
	return importProductCandidate{Product: p, Source: source, VariantIDs: ids, Images: images, Review: review}, nil
}

// Convert only explicitly supplied metric units using the inverse of the
// existing publication mapping; never infer a missing unit or round a weight.
func importPackageMetric(a importProductAttribute) (string, error) {
	base := "cm"
	if a.ID == "PACKAGE_WEIGHT" {
		base = "g"
	}
	raw, unit := a.Value, a.UnitID
	if unit == "" {
		parts := strings.Fields(raw)
		if len(parts) != 2 {
			return "", ErrImportConversionReview
		}
		raw, unit = parts[0], parts[1]
	}
	if a.Multi != "" || a.ValueID != "" || !publicationDecimal.MatchString(raw) || len(raw) > 20 {
		return "", ErrImportConversionReview
	}
	amount, ok := new(big.Rat).SetString(raw)
	factor, valid := packageMetricUnitFactor(base, unit)
	if !ok || !valid || amount.Sign() <= 0 {
		return "", ErrImportConversionReview
	}
	amount.Quo(amount, factor)
	if base == "g" && !amount.IsInt() {
		return "", ErrImportConversionReview
	}
	normalized := formatPackageRational(amount)
	exact, ok := new(big.Rat).SetString(normalized)
	if !ok || exact.Cmp(amount) != 0 {
		return "", ErrImportConversionReview
	}
	return normalized, nil
}

// The workbench has one set of packaging inputs. A product-level observation
// may supply the default for variants; without it all variants must agree and
// have evidence for a metric before we can populate that metric.
func applyImportPackageFields(f *collections.ListingFields, parent []importProductAttribute, rows []importConversionVariant) error {
	parentValues := make(map[string]string)
	for _, a := range parent {
		if !isPackagePublicationAttribute(a.ID) {
			continue
		}
		v, err := importPackageMetric(a)
		if err != nil {
			return err
		}
		parentValues[a.ID] = v
	}
	for _, spec := range []struct {
		id  string
		out *string
	}{
		{"PACKAGE_WEIGHT", &f.WeightG},
		{"PACKAGE_LENGTH", &f.LengthCM},
		{"PACKAGE_WIDTH", &f.WidthCM},
		{"PACKAGE_HEIGHT", &f.HeightCM},
	} {
		value := parentValues[spec.id]
		observed := 0
		for _, row := range rows {
			a, exists := row.attrs[spec.id]
			if !exists {
				continue
			}
			v, err := importPackageMetric(a)
			if err != nil {
				return err
			}
			if value != "" && value != v {
				return ErrImportConversionReview
			}
			value = v
			observed++
		}
		if parentValues[spec.id] == "" && observed != 0 && observed != len(rows) {
			return ErrImportConversionReview
		}
		*spec.out = value
	}
	return nil
}

type importProductAttribute struct {
	ID, Value, ValueID, UnitID string
	// Canonical JSON of explicit multi-value facts. The current workbench
	// field is scalar; never turn multiple official values into a fake ID.
	Multi string
}

func (a importProductAttribute) categoryField(category string) collections.ListingCategoryAttribute {
	return collections.ListingCategoryAttribute{
		CategoryID: category, ID: a.ID, Value: a.Value, ValueID: a.ValueID, UnitID: a.UnitID,
	}
}

type importConversionVariant struct {
	id, sku string
	attrs   map[string]importProductAttribute
}

type importAttributeValue struct {
	ID     *string `json:"id"`
	Name   *string `json:"name"`
	Struct *struct {
		Number json.Number `json:"number"`
		Unit   string      `json:"unit"`
	} `json:"struct"`
}

func importProductAttributes(raw json.RawMessage) ([]importProductAttribute, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var fields []struct {
		ID      string  `json:"id"`
		Value   *string `json:"value_name"`
		ValueID *string `json:"value_id"`
		Struct  *struct {
			Number json.Number `json:"number"`
			Unit   string      `json:"unit"`
		} `json:"value_struct"`
		Values []importAttributeValue `json:"values"`
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, ErrImportConversionReview
	}
	result := []importProductAttribute{}
	seen := map[string]bool{}
	for _, field := range fields {
		if field.ID == "" || seen[field.ID] {
			return nil, ErrImportConversionReview
		}
		seen[field.ID] = true
		a := importProductAttribute{ID: field.ID}
		if field.Value != nil {
			a.Value = *field.Value
		}
		if field.ValueID != nil {
			a.ValueID = *field.ValueID
		}
		if field.Struct != nil {
			if a.ValueID != "" || field.Struct.Number == "" || field.Struct.Unit == "" {
				return nil, ErrImportConversionReview
			}
			a.Value, a.UnitID = field.Struct.Number.String(), field.Struct.Unit
		}
		if len(field.Values) > 1 {
			// Preserve each value separately in review evidence. Sorting the
			// serialized records makes equivalent unordered sets comparable.
			values := make([]string, 0, len(field.Values))
			for _, value := range field.Values {
				raw, err := json.Marshal(value)
				if err != nil {
					return nil, err
				}
				values = append(values, string(raw))
			}
			slices.Sort(values)
			if len(slices.Compact(slices.Clone(values))) != len(values) {
				return nil, ErrImportConversionReview
			}
			a.Multi = "[" + strings.Join(values, ",") + "]"
			a.Value, a.ValueID, a.UnitID = "", "", ""
		} else if len(field.Values) == 1 {
			v := field.Values[0]
			nested := importProductAttribute{ID: a.ID}
			if v.ID != nil {
				nested.ValueID = *v.ID
			}
			if v.Name != nil {
				nested.Value = *v.Name
			}
			if v.Struct != nil {
				if nested.ValueID != "" || v.Struct.Number == "" || v.Struct.Unit == "" {
					return nil, ErrImportConversionReview
				}
				nested.Value, nested.UnitID = v.Struct.Number.String(), v.Struct.Unit
			}
			if (a.ValueID != "" && nested.ValueID != "" && a.ValueID != nested.ValueID) ||
				(a.UnitID != "" && nested.UnitID != "" && a.UnitID != nested.UnitID) ||
				(a.Value != "" && nested.Value != "" && a.Value != nested.Value &&
					!(a.UnitID == "" && nested.UnitID != "" && a.Value == nested.Value+" "+nested.UnitID)) {
				return nil, ErrImportConversionReview
			}
			if nested.ValueID != "" {
				a.ValueID = nested.ValueID
			}
			if nested.Value != "" {
				a.Value = nested.Value
			}
			if nested.UnitID != "" {
				a.UnitID = nested.UnitID
			}
		}
		if (a.ID == "SIZE_GRID_ID" || a.ID == "SIZE_GRID_ROW_ID") && (strings.TrimSpace(a.Value) == "" || a.Multi != "" || (a.ValueID != "" && a.ValueID != a.Value)) {
			return nil, ErrImportConversionReview
		}
		if strings.TrimSpace(a.Value) == "" && a.ValueID == "" && a.Multi == "" {
			continue
		}
		result = append(result, a)
	}
	return result, nil
}

func mergeImportProductAttributes(groups ...[]importProductAttribute) (map[string]importProductAttribute, error) {
	out := map[string]importProductAttribute{}
	for _, group := range groups {
		for _, a := range group {
			if previous, exists := out[a.ID]; exists && previous != a {
				return nil, ErrImportConversionReview
			}
			out[a.ID] = a
		}
	}
	return out, nil
}

func validImportPermalink(site, raw string) bool {
	host := map[string]string{
		"MLM": "mercadolibre.com.mx", "MLB": "mercadolivre.com.br",
		"MLA": "mercadolibre.com.ar", "MLC": "mercadolibre.cl", "MCO": "mercadolibre.com.co",
	}[site]
	u, err := url.Parse(raw)
	if err != nil || host == "" || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Path == "" || u.Path == "/" {
		return false
	}
	actual := strings.ToLower(u.Hostname())
	return actual == host || strings.HasSuffix(actual, "."+host)
}
