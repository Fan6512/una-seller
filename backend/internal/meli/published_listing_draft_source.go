package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

const publishedDraftMaxGET = 4

// This permit belongs only to the selected-source import. Like the existing
// store read permit, it admits a single request without holding a transaction
// across HTTP. Recheck at dispatch, not before waiting for the request gate.
type publishedDraftReadPermitKey struct{}
type publishedDraftReadPermit func(context.Context) error

func (s *Service) checkPublishedDraftReadPermit(ctx context.Context, owner string, snap publishedDraftSnapshot, scope ListingScope) error {
	row, child, err := listingScopeFromReader(ctx, s.db, owner, snap.source.StoreID, scope)
	if err != nil {
		return ErrListingAuthorizationChanged
	}
	if row.operationsPaused {
		return ErrStoreOperationsPaused
	}
	if child != snap.source.SellerID || row.sellerID != snap.source.MerchantID ||
		!bytes.Equal(row.marketsJSON, snap.row.marketsJSON) || !bytes.Equal(row.accessCipher, snap.row.accessCipher) ||
		row.expires == nil || snap.row.expires == nil || !row.expires.Equal(*snap.row.expires) || !row.expires.After(time.Now()) {
		return ErrListingAuthorizationChanged
	}
	return nil
}

func publishedIdentityConflict(observed, expected string) bool {
	return observed != "" && expected != "" && observed != expected
}

// A cache hit is enough to create an incomplete draft; do not poll or read
// unrelated listings to manufacture complete evidence.
func (s *Service) enrichPublishedDraft(ctx context.Context, owner string, snap publishedDraftSnapshot, scope ListingScope) (collections.OwnProduct, error) {
	src := snap.source
	draft := projectPublishedListingDraft(snap.detail, snap.raw, src, snap.parentCategory)
	needsRead := slices.ContainsFunc(draft.PublishedListingSource.Missing, func(m string) bool {
		return m != "independent_images" && (m != "title_language" || snap.detail.SitelessID != nil || snap.detail.UserProduct != nil)
	})
	if !needsRead && draft.PublishedListingSource.SourcePrice != "" && draft.PublishedListingSource.SourceCurrency != "" {
		return draft, nil
	}
	limited := func(p collections.OwnProduct) collections.OwnProduct {
		p.PublishedListingSource.Missing = append(p.PublishedListingSource.Missing, "source_read_limited")
		return p
	}
	if snap.row.expires == nil || !snap.row.expires.After(time.Now().Add(14*time.Second)) {
		return limited(draft), nil
	}
	auth, err := s.accessFromSnapshot(owner, snap.row)
	if err != nil {
		if errors.Is(err, ErrStoreOperationsPaused) {
			return collections.OwnProduct{}, err
		}
		return limited(draft), nil
	}
	// Same shared GET pacing/cooldown as the existing copy reader. No retries
	// hidden inside the budget; selected item, parent, UP, description only.
	readScope := withStoreOperationScope(ctx, owner, src.StoreID, false)
	readScope = context.WithValue(readScope, publishedDraftReadPermitKey{}, publishedDraftReadPermit(func(ctx context.Context) error {
		return s.checkPublishedDraftReadPermit(ctx, owner, snap, scope)
	}))
	readCtx, cancel := context.WithTimeout(readScope, 13*time.Second)
	defer cancel()
	base := s.importSourceGetterWithRetry(readCtx, auth.AccessToken, nil)
	calls := 0
	var selectedRaw json.RawMessage
	var selected, parentObserved ImportSourceItem
	selectedPath := "/marketplace/items/" + src.ListingID + "?include_attributes=all"
	get := func(path string, target any) error {
		if calls >= publishedDraftMaxGET {
			return ErrImportSourceBudgetExceeded
		}
		calls++
		var raw json.RawMessage
		if err := base(path, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return ErrImportSourceIncomplete
		}
		if item, ok := target.(*ImportSourceItem); ok {
			expectedID := strings.TrimSuffix(strings.TrimPrefix(path, "/marketplace/items/"), "?include_attributes=all")
			expectedSite, expectedSeller, expectedLogistic := "CBT", src.MerchantID, ""
			if path == selectedPath {
				expectedSite, expectedSeller, expectedLogistic = src.SiteID, src.SellerID, src.LogisticType
			}
			// Explicit contradictions take priority over missing evidence.
			if publishedIdentityConflict(item.ID, expectedID) || publishedIdentityConflict(item.Site, expectedSite) ||
				publishedIdentityConflict(item.Seller.String(), expectedSeller) || publishedIdentityConflict(item.Logistic, expectedLogistic) ||
				(item.Global != "" && item.Parent != "" && item.Global != item.Parent) {
				return ErrListingIdentity
			}
			if path != selectedPath && (publishedIdentityConflict(item.Siteless, selected.Siteless) ||
				publishedIdentityConflict(item.Family.String(), selected.Family.String())) {
				return ErrListingIdentity
			}
			if item.ID == "" || item.Site == "" || item.Seller == "" || (path == selectedPath && item.Logistic == "") {
				return ErrImportSourceIncomplete
			}
			if path == selectedPath {
				selected, selectedRaw = *item, raw
			} else {
				parentObserved = *item
			}
		}
		if u, ok := target.(*ImportSourceUP); ok {
			if publishedIdentityConflict(u.ID, strings.TrimPrefix(path, "/user-products/")) ||
				publishedIdentityConflict(u.Seller.String(), src.MerchantID) ||
				publishedIdentityConflict(u.Family.String(), selected.Family.String()) ||
				publishedIdentityConflict(u.Family.String(), parentObserved.Family.String()) {
				return ErrListingIdentity
			}
			if u.ID == "" || u.Seller == "" || u.Family == "" {
				return ErrImportSourceIncomplete
			}
		}
		return nil
	}
	anchors, readErr := readImportSelectionAnchors(src.MerchantID, auth.Markets, scope, src.SellerID, src.ListingID, get)
	if errors.Is(readErr, ErrListingIdentity) || errors.Is(readErr, ErrStoreOperationsPaused) || errors.Is(readErr, ErrListingAuthorizationChanged) {
		return collections.OwnProduct{}, readErr
	}
	incomplete := readErr != nil
	var up ImportSourceUP
	var desc ImportSourceDescription
	parentCategory := snap.parentCategory
	raw := snap.raw
	if len(selectedRaw) > 0 {
		raw = overlayPublishedDraft(raw, selectedRaw)
	}
	if readErr == nil {
		// The existing anchor reader proves the selected parent's identity.
		// Read only this selected UP, never its family or other aliases.
		if cbtCategoryID.MatchString(anchors.parent.Category) {
			category := anchors.parent.Category
			parentCategory = &category
		}
		raw = fillPublishedDraftParent(raw, anchors.parent)
		if anchors.siteless != "" {
			var upErr error
			up, upErr = loadImportUP(src.MerchantID, anchors.siteless, get)
			if upErr == nil && ((anchors.item.Family != "" && anchors.item.Family.String() != up.Family.String()) ||
				(anchors.parent.Family != "" && anchors.parent.Family.String() != up.Family.String())) {
				upErr = ErrListingIdentity
			}
			if errors.Is(upErr, ErrListingIdentity) || errors.Is(upErr, ErrStoreOperationsPaused) || errors.Is(upErr, ErrListingAuthorizationChanged) {
				return collections.OwnProduct{}, upErr
			}
			if upErr != nil {
				incomplete = true
				up = ImportSourceUP{}
			} else {
				src.SelectedUPOnly = true
				if cbtCategoryID.MatchString(up.Category) {
					if parentCategory != nil && *parentCategory != up.Category {
						parentCategory = nil
						incomplete = true
					} else {
						category := up.Category
						parentCategory = &category
					}
				}
				raw = fillPublishedDraftUP(raw, up)
			}
		}
	}
	// Use a verified CBT parent for site-localized descriptions, or the
	// existing selected site item read path when no parent could be proved.
	descPath := "/items/" + src.ListingID + "/description"
	if readErr == nil {
		q := url.Values{"site_id": {src.SiteID}, "logistic_type": {src.LogisticType}}
		descPath = "/marketplace/items/" + anchors.parentID + "/description?" + q.Encode()
	}
	if draft.Description == "" || slices.Contains(draft.PublishedListingSource.Missing, "description_language") {
		if err = get(descPath, &desc); err != nil {
			if errors.Is(err, ErrStoreOperationsPaused) || errors.Is(err, ErrListingAuthorizationChanged) {
				return collections.OwnProduct{}, err
			}
			incomplete = true
		}
	}
	if ctx.Err() != nil {
		return collections.OwnProduct{}, ctx.Err()
	}
	// Keep unknown provider fields out; preserve cache if a read was absent.
	var detail listingDetail
	if json.Unmarshal(raw, &detail) != nil || detail.ID != src.ListingID || detail.Site != src.SiteID || detail.Seller.String() != src.SellerID {
		return collections.OwnProduct{}, ErrListingIdentity
	}
	if sourceText := publishedDraftDescription(desc); sourceText != "" {
		fields := rawDraftFields(raw)
		value, _ := json.Marshal(sourceText)
		fields["description"] = value
		raw, _ = json.Marshal(fields)
	}
	src.OfficialReads = calls
	if len(selectedRaw) > 0 {
		now := time.Now().UTC()
		src.EnrichedAt = &now
	}
	draft = projectPublishedListingDraft(detail, raw, src, parentCategory)
	if lang := importLanguage(up.Locale); lang != "" && strings.TrimSpace(up.FamilyName) != "" {
		title := up.FamilyName
		if utf8.RuneCountInString(title) <= 500 && (lang == "en" || utf8.RuneCountInString(title) <= collections.LocalizedTitleLimit) {
			switch lang {
			case "en":
				draft.ListingFields.Titles.English = title
			case "es":
				draft.ListingFields.Titles.Spanish = title
			case "pt":
				draft.ListingFields.Titles.Portuguese = title
			}
			draft.PublishedListingSource.Missing = slices.DeleteFunc(draft.PublishedListingSource.Missing, func(x string) bool { return x == "title_language" })
		}
	}
	if desc.Translated != nil && validPublishedDraftText(*desc.Translated) {
		lang := importTranslatedLanguage(src.SiteID)
		if lang != "" {
			// Only the existing documented translated_plain_text field proves this
			// selected site's language. It is not a new generated translation.
			draft.ListingFields.Descriptions = &collections.LocalizedDescriptions{}
			switch lang {
			case "es":
				draft.ListingFields.Descriptions.Spanish = *desc.Translated
			case "pt":
				draft.ListingFields.Descriptions.Portuguese = *desc.Translated
			}
			draft.PublishedListingSource.Missing = slices.DeleteFunc(draft.PublishedListingSource.Missing, func(x string) bool { return x == "description_language" })
		}
	}
	if incomplete {
		draft = limited(draft)
	}
	return draft, nil
}

func rawDraftFields(raw json.RawMessage) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &fields)
	return fields
}
func usefulDraftField(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte(`""`))
}
func overlayPublishedDraft(cache, observed json.RawMessage) json.RawMessage {
	fields, n := rawDraftFields(cache), rawDraftFields(observed)
	for _, k := range []string{"title", "category_id", "available_quantity", "last_updated", "permalink", "attributes", "variations", "pictures", "seller_custom_field", "cbt_item_id", "parent_item_id"} {
		if usefulDraftField(n[k]) {
			fields[k] = n[k]
		}
	}
	if usefulDraftField(n["price"]) && usefulDraftField(n["currency_id"]) {
		fields["price"], fields["currency_id"] = n["price"], n["currency_id"]
	}
	b, _ := json.Marshal(fields)
	return b
}
func fillDraftAttributes(fields map[string]json.RawMessage, other json.RawMessage) {
	var current, next []json.RawMessage
	if json.Unmarshal(fields["attributes"], &current) != nil {
		current = nil
	}
	if json.Unmarshal(other, &next) != nil {
		return
	}
	seen := map[string]bool{}
	idOf := func(raw json.RawMessage) string {
		var a struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(raw, &a)
		return a.ID
	}
	for _, raw := range current {
		seen[idOf(raw)] = true
	}
	for _, raw := range next {
		if id := idOf(raw); id != "" && !seen[id] {
			current = append(current, raw)
			seen[id] = true
		}
	}
	if len(current) > 0 {
		fields["attributes"], _ = json.Marshal(current)
	}
}
func hasDraftPictures(raw json.RawMessage) bool {
	p, err := decodeImportPictures(raw)
	if err != nil {
		return false
	}
	for _, pic := range p {
		if importPictureURL(pic) != "" {
			return true
		}
	}
	return false
}
func fillPublishedDraftParent(raw json.RawMessage, parent ImportSourceItem) json.RawMessage {
	fields := rawDraftFields(raw)
	fillDraftAttributes(fields, parent.Attributes)
	if !hasDraftPictures(fields["pictures"]) && hasDraftPictures(parent.Pictures) {
		fields["pictures"] = parent.Pictures
	}
	if !usefulDraftField(fields["variations"]) && usefulDraftField(parent.Variations) && parent.Siteless == "" {
		fields["variations"] = parent.Variations
	}
	if !usefulDraftField(fields["seller_custom_field"]) && usefulDraftField(parent.SKU) {
		fields["seller_custom_field"] = parent.SKU
	}
	b, _ := json.Marshal(fields)
	return b
}
func fillPublishedDraftUP(raw json.RawMessage, up ImportSourceUP) json.RawMessage {
	fields := rawDraftFields(raw)
	fillDraftAttributes(fields, up.Attributes)
	if !hasDraftPictures(fields["pictures"]) && hasDraftPictures(up.Pictures) {
		fields["pictures"] = up.Pictures
	}
	// Verified selected UP is one member, not a full family.
	if !usefulDraftField(fields["variations"]) {
		fields["variations"] = json.RawMessage("[]")
	}
	b, _ := json.Marshal(fields)
	return b
}
func validPublishedDraftText(value string) bool {
	return strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) <= 20000 && collections.IsPlainListingText(value)
}
func publishedDraftDescription(desc ImportSourceDescription) string {
	for _, p := range []*string{desc.Plain, desc.Translated, desc.Text} {
		if p != nil && validPublishedDraftText(*p) {
			return *p
		}
	}
	return ""
}
