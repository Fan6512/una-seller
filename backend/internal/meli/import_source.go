package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	ErrImportSourceIncomplete = errors.New("marketplace import source evidence incomplete")
	importUPID                = regexp.MustCompile(`^U[0-9]{1,30}$`)
)

// ImportSourceKey is scoped to the UNA owner and CBT merchant, never a site seller.
type ImportSourceKey struct {
	Owner    string
	Merchant string
	Model    string
	ID       string
}

type ImportSourceItem struct {
	ID           string          `json:"id"`
	Site         string          `json:"site_id"`
	Seller       json.Number     `json:"seller_id"`
	Logistic     string          `json:"user_logistic_type"`
	Global       string          `json:"cbt_item_id"`
	Parent       string          `json:"parent_item_id"`
	UP           string          `json:"user_product_id"`
	Siteless     string          `json:"siteless_user_product_id"`
	Family       json.Number     `json:"siteless_family_id"`
	FamilyName   string          `json:"family_name"`
	Tags         []string        `json:"tags"`
	Title        string          `json:"title"`
	Category     string          `json:"category_id"`
	Permalink    string          `json:"permalink"`
	Pictures     json.RawMessage `json:"pictures"`
	Attributes   json.RawMessage `json:"attributes"`
	Variations   json.RawMessage `json:"variations"`
	Price        json.RawMessage `json:"price"`
	Currency     json.RawMessage `json:"currency_id"`
	SKU          json.RawMessage `json:"seller_custom_field"`
	Markets      []importLink    `json:"marketplace_items"`
}

type importLink struct {
	Item     string      `json:"item_id"`
	Site     string      `json:"site_id"`
	Logistic string      `json:"logistic_type"`
	Seller   json.Number `json:"user_id"`
	Siteless string      `json:"siteless_user_product_id"`
}

type ImportSourceUP struct {
	ID         string          `json:"id"`
	Seller     json.Number     `json:"user_id"`
	Family     json.Number     `json:"family_id"`
	FamilyName string          `json:"family_name"`
	Category   string          `json:"category_id"`
	Pictures   json.RawMessage `json:"pictures"`
	Attributes json.RawMessage `json:"attributes"`
	Locale     string          `json:"locale"`
}

type ImportSourceAlias struct {
	Item        ImportSourceItem
	Description string
}

type ImportSourceVariant struct {
	UP      ImportSourceUP
	Aliases []ImportSourceAlias
}

type ImportSource struct {
	Key      ImportSourceKey
	Legacy   *ImportSourceItem
	Aliases  []ImportSourceAlias
	Variants []ImportSourceVariant
}

// ReadImportSource is a GET-only, internal readback primitive. It creates no
// product, source mapping, image asset, job or publication. The caller must
// supply an authenticated UNA owner. Missing evidence is not a legacy fallback.
func (s *Service) ReadImportSource(ctx context.Context, owner, store string, scope ListingScope, itemID string) (ImportSource, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	row, child, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return ImportSource{}, err
	}
	if scope.Site == "CBT" || scope.Logistic == "" || row.marketsStatus != "verified" {
		return ImportSource{}, ErrSiteNotAuthorized
	}
	if row.expires == nil || !row.expires.After(time.Now().Add(90*time.Second)) {
		return ImportSource{}, ErrListingTokenExpired
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return ImportSource{}, err
	}
	// Bound cumulative response size in addition to listingGET's per-response cap.
	total := 0
	get := func(path string, target any) error {
		var raw json.RawMessage
		status, err := s.listingGET(ctx, auth.AccessToken, path, &raw, nil)
		if err != nil {
			return err
		}
		total += len(raw)
		if status != http.StatusOK || total > 16<<20 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return ErrImportSourceIncomplete
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return ErrListingResponse
		}
		return nil
	}
	result, err := readImportSource(owner, row.sellerID, auth.Markets, scope, child, itemID, get)
	if err != nil {
		return ImportSource{}, err
	}
	current, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return ImportSource{}, err
	}
	if seller != child || current.sellerID != row.sellerID || current.marketsStatus != row.marketsStatus ||
		!bytes.Equal(current.marketsJSON, row.marketsJSON) || !bytes.Equal(current.accessCipher, row.accessCipher) {
		return ImportSource{}, ErrListingAuthorizationChanged
	}
	return result, nil
}

type importGetter func(path string, target any) error

func importParent(item ImportSourceItem) (string, error) {
	id := item.Global
	if id == "" {
		id = item.Parent
	}
	if !listingID.MatchString(id) || !strings.HasPrefix(id, "CBT") || (item.Parent != "" && item.Parent != id) {
		return "", ErrImportSourceIncomplete
	}
	return id, nil
}

func importUPHint(item ImportSourceItem) bool {
	return item.Siteless != "" || item.Family != "" || item.FamilyName != "" || slices.Contains(item.Tags, "user_product_listing")
}

func readImportSource(owner, merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter) (ImportSource, error) {
	if !sellerID.MatchString(merchant) || !sellerID.MatchString(child) || !listingID.MatchString(selected) ||
		scope.Site == "CBT" || !strings.HasPrefix(selected, scope.Site) || scope.Logistic == "" {
		return ImportSource{}, ErrListingIdentity
	}
	marketSeller := func(site, logistic string) string {
		seller := ""
		for _, market := range markets {
			if market.SiteID == site && market.LogisticType == logistic {
				if seller != "" {
					return ""
				}
				seller = market.UserID.String()
			}
		}
		return seller
	}
	if marketSeller(scope.Site, scope.Logistic) != child {
		return ImportSource{}, ErrListingIdentity
	}
	items := map[string]ImportSourceItem{}
	loadItem := func(id string) (ImportSourceItem, error) {
		if !listingID.MatchString(id) {
			return ImportSourceItem{}, ErrListingIdentity
		}
		if item, ok := items[id]; ok {
			return item, nil
		}
		var item ImportSourceItem
		if err := get("/marketplace/items/"+id+"?include_attributes=all", &item); err != nil {
			return item, err
		}
		if item.ID != id || !strings.HasPrefix(id, item.Site) || len(item.Site) != 3 || !sellerID.MatchString(item.Seller.String()) {
			return item, ErrListingIdentity
		}
		items[id] = item
		return item, nil
	}
	item, err := loadItem(selected)
	if err != nil {
		return ImportSource{}, err
	}
	if item.Site != scope.Site || item.Logistic != scope.Logistic || item.Seller.String() != child {
		return ImportSource{}, ErrListingIdentity
	}
	parentID, err := importParent(item)
	if err != nil {
		return ImportSource{}, err
	}
	parent, err := loadItem(parentID)
	if err != nil {
		return ImportSource{}, err
	}
	if parent.Site != "CBT" || parent.Seller.String() != merchant {
		return ImportSource{}, ErrListingIdentity
	}
	// The documented parent marketplace_items relationship may expose the
	// siteless ID even when the selected site item does not.
	siteless := item.Siteless
	for _, link := range parent.Markets {
		if link.Item != selected {
			continue
		}
		if link.Site != scope.Site || (link.Logistic != "" && link.Logistic != scope.Logistic) || (link.Seller != "" && link.Seller.String() != child) {
			return ImportSource{}, ErrListingIdentity
		}
		if link.Siteless != "" {
			if siteless != "" && siteless != link.Siteless {
				return ImportSource{}, ErrListingIdentity
			}
			siteless = link.Siteless
		}
	}
	if parent.Siteless != "" {
		if siteless != "" && siteless != parent.Siteless {
			return ImportSource{}, ErrListingIdentity
		}
		siteless = parent.Siteless
	}
	// Do not treat an unresolved UP or mixed migration as a legacy product.
	if siteless == "" && (importUPHint(item) || importUPHint(parent) || slices.ContainsFunc(parent.Markets, func(link importLink) bool { return link.Siteless != "" })) {
		return ImportSource{}, ErrImportSourceIncomplete
	}

	seenItems := map[string]bool{}
	readAlias := func(link importLink, root, up string) (ImportSourceAlias, error) {
		if seenItems[link.Item] || len(seenItems) >= 500 {
			return ImportSourceAlias{}, ErrImportSourceIncomplete
		}
		local, err := loadItem(link.Item)
		if err != nil {
			return ImportSourceAlias{}, err
		}
		seller := marketSeller(local.Site, local.Logistic)
		if seller == "" || seller != local.Seller.String() || local.Site == "CBT" || local.Site != link.Site ||
			(link.Logistic != "" && local.Logistic != link.Logistic) || (link.Seller != "" && seller != link.Seller.String()) ||
			(local.Siteless != "" && local.Siteless != up) || (up == "" && importUPHint(local)) {
			return ImportSourceAlias{}, ErrListingIdentity
		}
		actualRoot, err := importParent(local)
		if err != nil || actualRoot != root {
			return ImportSourceAlias{}, ErrListingIdentity
		}
		for _, evidence := range items[root].Markets {
			if evidence.Item == link.Item && evidence.Siteless != "" && evidence.Siteless != up {
				return ImportSourceAlias{}, ErrListingIdentity
			}
		}
		if up != "" && (!strings.HasPrefix(local.UP, local.Site+"U") || !sellerID.MatchString(strings.TrimPrefix(local.UP, local.Site+"U"))) {
			return ImportSourceAlias{}, ErrImportSourceIncomplete
		}
		var desc struct {
			Plain      *string `json:"plain_text"`
			Translated *string `json:"translated_plain_text"`
			Text       *string `json:"text"`
		}
		q := url.Values{"site_id": {local.Site}, "logistic_type": {local.Logistic}}
		if err := get("/marketplace/items/"+root+"/description?"+q.Encode(), &desc); err != nil {
			return ImportSourceAlias{}, err
		}
		value := desc.Plain
		if value == nil {
			value = desc.Translated
		}
		if value == nil {
			value = desc.Text
		}
		if value == nil {
			return ImportSourceAlias{}, ErrImportSourceIncomplete
		}
		seenItems[link.Item] = true
		return ImportSourceAlias{Item: local, Description: *value}, nil
	}
	sortAliases := func(aliases []ImportSourceAlias) {
		slices.SortFunc(aliases, func(a, b ImportSourceAlias) int { return strings.Compare(a.Item.ID, b.Item.ID) })
	}
	if siteless == "" {
		var mapping struct {
			Item    string       `json:"item_id"`
			Markets []importLink `json:"marketplace_items"`
		}
		if err := get("/items/"+parentID+"/marketplace_items", &mapping); err != nil {
			return ImportSource{}, err
		}
		if mapping.Item != parentID || len(mapping.Markets) == 0 {
			return ImportSource{}, ErrImportSourceIncomplete
		}
		result := ImportSource{Key: ImportSourceKey{owner, merchant, "legacy", parentID}, Legacy: &parent}
		for _, link := range mapping.Markets {
			alias, err := readAlias(link, parentID, "")
			if err != nil {
				return ImportSource{}, err
			}
			result.Aliases = append(result.Aliases, alias)
		}
		if !seenItems[selected] {
			return ImportSource{}, ErrImportSourceIncomplete
		}
		sortAliases(result.Aliases)
		return result, nil
	}

	loadUP := func(id string) (ImportSourceUP, error) {
		var up ImportSourceUP
		if !importUPID.MatchString(id) {
			return up, ErrListingIdentity
		}
		if err := get("/user-products/"+id, &up); err != nil {
			return up, err
		}
		if up.ID != id || up.Seller.String() != merchant || !sellerID.MatchString(up.Family.String()) {
			return up, ErrListingIdentity
		}
		return up, nil
	}
	first, err := loadUP(siteless)
	if err != nil {
		return ImportSource{}, err
	}
	familyID := first.Family.String()
	if (item.Family != "" && item.Family.String() != familyID) || (parent.Family != "" && parent.Family.String() != familyID) {
		return ImportSource{}, ErrListingIdentity
	}
	var family struct {
		ID      json.Number `json:"family_id"`
		Seller  json.Number `json:"user_id"`
		Members []string    `json:"user_products_ids"`
	}
	if err := get("/sites/CBT/user-products-families/"+familyID, &family); err != nil {
		return ImportSource{}, err
	}
	if family.ID.String() != familyID || family.Seller.String() != merchant || !slices.Contains(family.Members, siteless) {
		return ImportSource{}, ErrListingIdentity
	}
	if len(family.Members) == 0 || len(family.Members) > 100 {
		return ImportSource{}, ErrImportSourceIncomplete
	}
	slices.Sort(family.Members)
	result := ImportSource{Key: ImportSourceKey{owner, merchant, "up", familyID}}
	selectedVerified := false
	for i, id := range family.Members {
		if i > 0 && family.Members[i-1] == id {
			return ImportSource{}, ErrImportSourceIncomplete
		}
		up := first
		if id != siteless {
			up, err = loadUP(id)
			if err != nil {
				return ImportSource{}, err
			}
		}
		if up.Family.String() != familyID {
			return ImportSource{}, ErrListingIdentity
		}
		var mapping []struct {
			Item     string       `json:"item_id"`
			Owner    json.Number  `json:"owner_id"`
			Site     string       `json:"site_id"`
			Siteless string       `json:"siteless_user_product_id"`
			Links    []importLink `json:"site_items"`
		}
		if err := get("/marketplace/user-products/"+id+"/mapping", &mapping); err != nil {
			return ImportSource{}, err
		}
		if len(mapping) == 0 {
			return ImportSource{}, ErrImportSourceIncomplete
		}
		variant := ImportSourceVariant{UP: up}
		for _, m := range mapping {
			if m.Owner.String() != merchant || m.Site != "CBT" || m.Siteless != id || !listingID.MatchString(m.Item) || !strings.HasPrefix(m.Item, "CBT") {
				return ImportSource{}, ErrListingIdentity
			}
			root, err := loadItem(m.Item)
			if err != nil {
				return ImportSource{}, err
			}
			if root.Site != "CBT" || root.Seller.String() != merchant || (root.Siteless != "" && root.Siteless != id) {
				return ImportSource{}, ErrListingIdentity
			}
			for _, link := range m.Links {
				if link.Logistic == "" {
					return ImportSource{}, ErrImportSourceIncomplete
				}
				alias, err := readAlias(link, m.Item, id)
				if err != nil {
					return ImportSource{}, err
				}
				if alias.Item.Family != "" && alias.Item.Family.String() != familyID {
					return ImportSource{}, ErrListingIdentity
				}
				if link.Item == selected {
					if id != siteless || m.Item != parentID {
						return ImportSource{}, ErrListingIdentity
					}
					selectedVerified = true
				}
				variant.Aliases = append(variant.Aliases, alias)
			}
		}
		sortAliases(variant.Aliases)
		result.Variants = append(result.Variants, variant)
	}
	if !selectedVerified {
		return ImportSource{}, ErrImportSourceIncomplete
	}
	return result, nil
}
