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
	ID         string          `json:"id"`
	Site       string          `json:"site_id"`
	Seller     json.Number     `json:"seller_id"`
	Logistic   string          `json:"user_logistic_type"`
	Global     string          `json:"cbt_item_id"`
	Parent     string          `json:"parent_item_id"`
	UP         string          `json:"user_product_id"`
	Siteless   string          `json:"siteless_user_product_id"`
	Family     json.Number     `json:"siteless_family_id"`
	FamilyName string          `json:"family_name"`
	SiteFamily json.Number     `json:"family_id"`
	Status     string          `json:"status"`
	Tags       []string        `json:"tags"`
	Title      string          `json:"title"`
	Category   string          `json:"category_id"`
	Permalink  string          `json:"permalink"`
	Pictures   json.RawMessage `json:"pictures"`
	Attributes json.RawMessage `json:"attributes"`
	Variations json.RawMessage `json:"variations"`
	Price      json.RawMessage `json:"price"`
	Currency   json.RawMessage `json:"currency_id"`
	SKU        json.RawMessage `json:"seller_custom_field"`
	Markets    []importLink    `json:"marketplace_items"`
}

type importLink struct {
	Item         string      `json:"item_id"`
	Site         string      `json:"site_id"`
	Logistic     string      `json:"logistic_type"`
	Seller       json.Number `json:"user_id,omitempty"`
	Siteless     string      `json:"siteless_user_product_id"`
	UP           string      `json:"user_product_id"`
	Parent       string      `json:"parent_id"`
	ParentSeller json.Number `json:"parent_user_id,omitempty"`
	ParentUP     string      `json:"parent_user_product_id"`
	SellerID     json.Number `json:"seller_id,omitempty"`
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

type ImportSourceDescription struct {
	Plain      *string `json:"plain_text"`
	Translated *string `json:"translated_plain_text"`
	Text       *string `json:"text"`
}

type ImportSourceAlias struct {
	Item                ImportSourceItem
	Description         string
	DescriptionEvidence ImportSourceDescription
	// Preserve the exact official UP mapping link that was validated against
	// the local item. Family proof construction must not reconstruct optional
	// identity fields from the CBT parent's optional marketplace_items array.
	identityLink importLink
}

type ImportSourceVariant struct {
	UP      ImportSourceUP
	Parents []ImportSourceItem
	Aliases []ImportSourceAlias
}

type ImportSource struct {
	Key       ImportSourceKey
	Legacy    *ImportSourceItem
	Aliases   []ImportSourceAlias
	Variants  []ImportSourceVariant
	Migration *ImportSourceMigration
	// The public migration API is forward-only. Before any write, reconcile
	// existing Legacy identities and the selected batch for this merchant.
	RequiresLegacyReconciliation bool
}

// ReadImportSource is a GET-only, internal readback primitive. It creates no
// product, source mapping, image asset, job or publication. The caller must
// supply an authenticated UNA owner. Missing evidence is not a legacy fallback.
func (s *Service) ReadImportSource(ctx context.Context, owner, store string, scope ListingScope, itemID string) (ImportSource, error) {
	ctx = withStoreOperationScope(ctx, owner, store, false)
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
	get := s.importSourceGetter(ctx, auth.AccessToken)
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

const maxImportSourceCalls = 200

func (s *Service) importSourceGetter(ctx context.Context, token string) importGetter {
	return retryIncompleteImportItem(s.importSourceGetterWithRetry(ctx, token, nil))
}

func (s *Service) importSourceGetterWithRetry(ctx context.Context, token string, retryUntil *time.Time) importGetter {
	// Bound request count and cumulative response size. The Service-level gate
	// serializes source reads, paces requests and preserves Retry-After cooldown.
	total, calls := 0, 0
	return func(path string, target any) error {
		if err := checkCopyWorkerSend(ctx); err != nil {
			return err
		}
		if calls >= maxImportSourceCalls {
			return ErrImportSourceBudgetExceeded
		}
		calls++
		if err := s.importSourceRequests.acquireLane(ctx, importSourceLaneFromContext(ctx)); err != nil {
			return err
		}
		requestStarted := time.Now()
		var raw json.RawMessage
		var timing listingGETTiming
		var status int
		var err error
		if copyWorkerEpochFromContext(ctx) != nil {
			status, err = s.dispatchCopyWorkerGET(ctx, token, path, &raw, &timing)
			s.importSourceRequests.releaseMeasured(status, timing.retryAfter, timing.request+timing.body+timing.decode)
		} else {
			status, err = s.listingGET(ctx, token, path, &raw, &timing)
			s.importSourceRequests.releaseMeasured(status, timing.retryAfter, time.Since(requestStarted))
		}
		if err != nil {
			if status == http.StatusTooManyRequests && retryUntil != nil {
				*retryUntil = importSourceRetryDeadline(timing.retryAfter, time.Now())
			}
			return err
		}
		total += len(raw)
		if total > 16<<20 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return ErrImportSourceIncomplete
		}
		switch status {
		case http.StatusOK:
		case http.StatusPartialContent:
			if timing.contentRange {
				return ErrImportSourceIncomplete
			}
			if err := validatePartialImportItem(path, raw); err != nil {
				return err
			}
		default:
			return ErrImportSourceIncomplete
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return ErrListingResponse
		}
		return nil
	}
}

// An otherwise validated partial item may be missing a required field.
// Recovery must use a fresh, complete response, never a merged snapshot.
type importPartialMissingError struct {
	item ImportSourceItem
}

func (e *importPartialMissingError) Error() string { return ErrImportSourceIncomplete.Error() }
func (e *importPartialMissingError) Unwrap() error { return ErrImportSourceIncomplete }

// Wrap the already budgeted getter. Each GET, including the single recovery
// attempt, consumes the normal reservation, pacing and response-byte budget.
func retryIncompleteImportItem(get importGetter) importGetter {
	return func(path string, target any) error {
		err := get(path, target)
		var missing *importPartialMissingError
		if !errors.As(err, &missing) {
			return err
		}
		var raw json.RawMessage
		if err := get(path, &raw); err != nil {
			return err
		}
		// A recovery response with HTTP 200 must also be complete.
		if err := validatePartialImportItem(path, raw); err != nil {
			return err
		}
		var current ImportSourceItem
		if json.Unmarshal(raw, &current) != nil {
			return ErrListingResponse
		}
		old := missing.item
		if old.ID != current.ID || old.Site != current.Site || old.Seller != current.Seller ||
			old.Logistic != current.Logistic || (old.Global != "" && old.Global != current.Global) ||
			(old.Parent != "" && old.Parent != current.Parent) || (old.UP != "" && old.UP != current.UP) ||
			(old.Siteless != "" && old.Siteless != current.Siteless) || (old.Family != "" && old.Family != current.Family) ||
			(old.SiteFamily != "" && old.SiteFamily != current.SiteFamily) || (old.Status != "" && old.Status != current.Status) ||
			(old.Category != "" && old.Category != current.Category) ||
			(importUPHint(old) && !importUPHint(current)) ||
			(len(old.Markets) != 0 && !slices.Equal(old.Markets, current.Markets)) {
			return ErrListingIdentity
		}
		if !partialImportSizeAndVariantsPreserved(old, current) {
			return ErrImportSourceIncomplete
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return ErrListingResponse
		}
		return nil
	}
}

// The second response may add missing facts, but cannot erase or contradict
// known grid/row or variation evidence from the first. Compare normalized
// facts, not JSON formatting or array order; never merge the responses.
func partialImportSizeAndVariantsPreserved(old, current ImportSourceItem) bool {
	preserves := func(previous, fresh []importProductAttribute, gridOnly bool) bool {
		for _, a := range previous {
			if gridOnly && a.ID != "SIZE_GRID_ID" && a.ID != "SIZE_GRID_ROW_ID" {
				continue
			}
			if !slices.ContainsFunc(fresh, func(b importProductAttribute) bool {
				return a.ID == b.ID && (a.Value == "" || a.Value == b.Value) &&
					(a.ValueID == "" || a.ValueID == b.ValueID) && (a.UnitID == "" || a.UnitID == b.UnitID) &&
					(a.Multi == "" || a.Multi == b.Multi)
			}) {
				return false
			}
		}
		return true
	}
	oldAttrs, err := importProductAttributes(old.Attributes)
	if err != nil {
		return false
	}
	newAttrs, err := importProductAttributes(current.Attributes)
	if err != nil || !preserves(oldAttrs, newAttrs, true) {
		return false
	}
	type row struct {
		ID         json.Number     `json:"id"`
		Attributes json.RawMessage `json:"attributes"`
		Options    json.RawMessage `json:"attribute_combinations"`
	}
	var previous, fresh []row
	if len(old.Variations) != 0 && json.Unmarshal(old.Variations, &previous) != nil {
		return false
	}
	if json.Unmarshal(current.Variations, &fresh) != nil {
		return false
	}
	rowFacts := func(r row) ([]importProductAttribute, bool) {
		a, err := importProductAttributes(r.Attributes)
		if err != nil {
			return nil, false
		}
		b, err := importProductAttributes(r.Options)
		if err != nil {
			return nil, false
		}
		merged, err := mergeImportProductAttributes(a, b)
		if err != nil {
			return nil, false
		}
		facts := make([]importProductAttribute, 0, len(merged))
		for _, fact := range merged {
			facts = append(facts, fact)
		}
		return facts, true
	}
	for _, r := range previous {
		i := slices.IndexFunc(fresh, func(candidate row) bool { return candidate.ID == r.ID })
		if i < 0 {
			return false
		}
		a, ok := rowFacts(r)
		b, freshOK := rowFacts(fresh[i])
		if !ok || !freshOK || !preserves(a, b, false) {
			return false
		}
	}
	return true
}

// Validate before any raw-body checkpoint or cache. The caller must still
// prove authorization, parent/alias coverage and UP/Family or Legacy mapping.
func validatePartialImportItem(path string, raw json.RawMessage) error {
	var item struct {
		ImportSourceItem
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &item) != nil || len(item.Error) > 0 || !listingID.MatchString(item.ID) ||
		path != "/marketplace/items/"+item.ID+"?include_attributes=all" {
		return ErrImportSourceIncomplete
	}
	if item.Site != item.ID[:3] || !sellerID.MatchString(item.Seller.String()) {
		return ErrListingIdentity
	}
	missing := false
	if item.Site == "CBT" {
		if (item.Global != "" && item.Global != item.ID) || (item.Parent != "" && item.Parent != item.ID) {
			return ErrListingIdentity
		}
		for _, link := range item.Markets {
			if (link.Parent != "" && link.Parent != item.ID) || (link.ParentSeller != "" && link.ParentSeller != item.Seller) ||
				(link.Siteless != "" && item.UP != "" && item.UP != expectedCBTParentUPID(link.Siteless)) {
				return ErrListingIdentity
			}
		}
	} else {
		if item.Logistic == "" {
			return ErrImportSourceIncomplete
		}
		if item.Global == "" && item.Parent == "" {
			missing = true
		} else if _, err := importParent(item.ImportSourceItem); err != nil {
			return ErrListingIdentity
		}
	}
	if item.Title == "" || item.Category == "" {
		missing = true
	}
	if (item.Title != "" && strings.TrimSpace(item.Title) == "") ||
		(item.Category != "" && (!categoryIDPattern.MatchString(item.Category) || !strings.HasPrefix(item.Category, item.Site))) {
		return ErrImportSourceIncomplete
	}
	pictures, err := decodeImportPictures(item.Pictures)
	if err != nil || slices.ContainsFunc(pictures, func(p importPicture) bool { return p.ID == "" && importPictureURL(p) == "" }) {
		return ErrImportSourceIncomplete
	}
	if len(pictures) == 0 {
		missing = true
	}
	attrs, err := importProductAttributes(item.Attributes)
	if err != nil {
		return ErrImportSourceIncomplete
	}
	if len(attrs) == 0 {
		missing = true
	}
	var variants []struct {
		ID         json.Number     `json:"id"`
		Attributes json.RawMessage `json:"attributes"`
		Options    json.RawMessage `json:"attribute_combinations"`
	}
	if len(item.Variations) == 0 || bytes.Equal(bytes.TrimSpace(item.Variations), []byte("null")) {
		missing = true
	} else if json.Unmarshal(item.Variations, &variants) != nil || variants == nil || len(variants) > 100 {
		return ErrImportSourceIncomplete
	}
	// UP variants are projected from their own UP/parent attributes, not
	// from a nested Legacy variation list. Never discard an ambiguous row.
	up := importUPHint(item.ImportSourceItem) || slices.ContainsFunc(item.Markets, func(l importLink) bool {
		return l.Siteless != "" || l.UP != "" || l.ParentUP != ""
	})
	if up && len(variants) != 0 {
		return ErrImportSourceIncomplete
	}
	grid, topRow := "", ""
	for _, a := range attrs {
		switch a.ID {
		case "SIZE_GRID_ID":
			grid = a.Value
			if !sellerID.MatchString(grid) {
				return ErrImportSourceIncomplete
			}
		case "SIZE_GRID_ROW_ID":
			topRow = a.Value
		}
	}
	validRow := func(row string) bool {
		id, n, found := strings.Cut(row, ":")
		return found && grid != "" && id == grid && sellerID.MatchString(n)
	}
	if len(variants) == 0 {
		if (grid != "" || topRow != "") && !validRow(topRow) {
			return ErrImportSourceIncomplete
		}
	} else if topRow != "" {
		return ErrImportSourceIncomplete
	}
	seen := map[json.Number]bool{}
	for _, v := range variants {
		if !sellerID.MatchString(v.ID.String()) || seen[v.ID] {
			return ErrImportSourceIncomplete
		}
		seen[v.ID] = true
		a, err := importProductAttributes(v.Attributes)
		if err != nil {
			return ErrImportSourceIncomplete
		}
		opts, err := importProductAttributes(v.Options)
		if err != nil {
			return ErrImportSourceIncomplete
		}
		fields, err := mergeImportProductAttributes(opts, a)
		if err != nil || len(fields) == 0 {
			return ErrImportSourceIncomplete
		}
		row, ok := fields["SIZE_GRID_ROW_ID"]
		if _, nested := fields["SIZE_GRID_ID"]; nested || ok != (grid != "") || (ok && !validRow(row.Value)) {
			return ErrImportSourceIncomplete
		}
	}
	if missing {
		return &importPartialMissingError{item: item.ImportSourceItem}
	}
	return nil
}

// A site item can supply the UP identity even if the parent omits it.
// Legacy variation rows cannot be silently projected as one UP.
func hasImportVariations(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var rows []json.RawMessage
	return json.Unmarshal(raw, &rows) != nil || len(rows) > 0
}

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

// expectedCBTParentUPID follows Mercado Libre official CBT UP response examples:
// parent_user_product_id is "CBT" + siteless_user_product_id (for example CBTU...).
func expectedCBTParentUPID(siteless string) string { return "CBT" + siteless }

func importUPHint(item ImportSourceItem) bool {
	return item.UP != "" || item.Siteless != "" || item.Family != "" || item.SiteFamily != "" || item.FamilyName != "" || slices.Contains(item.Tags, "user_product_listing")
}

func readImportSource(owner, merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter) (ImportSource, error) {
	return readImportSourceMode(owner, merchant, markets, scope, child, selected, get, true)
}

// importSelectionAnchors is shared by both the complete reader and the batch
// identity probe. The item cache and market lookup keep the original full
// reader's request sequence intact.
type importSelectionAnchors struct {
	item, parent       ImportSourceItem
	parentID, siteless string
	items              map[string]ImportSourceItem
	loadItem           func(string) (ImportSourceItem, error)
	marketSeller       func(string, string) string
}

func readImportSelectionAnchors(merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter) (importSelectionAnchors, error) {
	if !sellerID.MatchString(merchant) || !sellerID.MatchString(child) || !listingID.MatchString(selected) ||
		scope.Site == "CBT" || !strings.HasPrefix(selected, scope.Site) || scope.Logistic == "" {
		return importSelectionAnchors{}, ErrListingIdentity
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
		return importSelectionAnchors{}, ErrListingIdentity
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
		return importSelectionAnchors{}, err
	}
	if item.Site != scope.Site || item.Logistic != scope.Logistic || item.Seller.String() != child {
		return importSelectionAnchors{}, ErrListingIdentity
	}
	parentID, err := importParent(item)
	if err != nil {
		return importSelectionAnchors{}, err
	}
	parent, err := loadItem(parentID)
	if err != nil {
		return importSelectionAnchors{}, err
	}
	if parent.Site != "CBT" || parent.Seller.String() != merchant {
		return importSelectionAnchors{}, ErrListingIdentity
	}
	// The documented parent marketplace_items relationship may expose the
	// siteless ID even when the selected site item does not.
	siteless := item.Siteless
	for _, link := range parent.Markets {
		if link.Item != selected {
			continue
		}
		hint := siteless
		if link.Siteless != "" {
			hint = link.Siteless
		} else if hint == "" {
			hint = parent.Siteless
		}
		if link.Site != scope.Site || (link.Logistic != "" && link.Logistic != scope.Logistic) ||
			!validImportLink(link, item, parentID, merchant, hint) {
			return importSelectionAnchors{}, ErrListingIdentity
		}
		if link.Siteless != "" {
			if siteless != "" && siteless != link.Siteless {
				return importSelectionAnchors{}, ErrListingIdentity
			}
			siteless = link.Siteless
		}
	}
	if parent.Siteless != "" {
		if siteless != "" && siteless != parent.Siteless {
			return importSelectionAnchors{}, ErrListingIdentity
		}
		siteless = parent.Siteless
	}
	if siteless != "" && hasImportVariations(parent.Variations) {
		return importSelectionAnchors{}, ErrImportSourceIncomplete
	}
	// A sibling alias must not contradict the selected root before a
	// coordinator can seal its Family proof.
	for _, link := range parent.Markets {
		if (link.Siteless != "" && link.Siteless != siteless) ||
			(link.ParentUP != "" && link.ParentUP != expectedCBTParentUPID(siteless)) ||
			(link.Parent != "" && link.Parent != parentID) ||
			(link.ParentSeller != "" && link.ParentSeller.String() != merchant) {
			return importSelectionAnchors{}, ErrListingIdentity
		}
	}
	// Do not treat an unresolved UP or mixed migration as a legacy product.
	if siteless == "" && (importUPHint(item) || importUPHint(parent) || slices.ContainsFunc(parent.Markets, func(link importLink) bool { return link.Siteless != "" || link.UP != "" || link.ParentUP != "" })) {
		return importSelectionAnchors{}, ErrImportSourceIncomplete
	}

	return importSelectionAnchors{item: item, parent: parent, parentID: parentID, siteless: siteless, items: items, loadItem: loadItem, marketSeller: marketSeller}, nil
}

func loadImportUP(merchant, id string, get importGetter) (ImportSourceUP, error) {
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

type importFamilyAnchor struct {
	first  ImportSourceUP
	family importSegmentFamily
}

func readImportFamilyAnchor(merchant string, item, parent ImportSourceItem, siteless string, get importGetter) (importFamilyAnchor, error) {
	first, err := loadImportUP(merchant, siteless, get)
	if err != nil {
		return importFamilyAnchor{}, err
	}
	familyID := first.Family.String()
	if (item.Family != "" && item.Family.String() != familyID) || (parent.Family != "" && parent.Family.String() != familyID) {
		return importFamilyAnchor{}, ErrListingIdentity
	}
	var family importSegmentFamily
	if err := get("/sites/CBT/user-products-families/"+familyID, &family); err != nil {
		return importFamilyAnchor{}, err
	}
	if family.ID.String() != familyID || family.Seller.String() != merchant || !slices.Contains(family.Members, siteless) {
		return importFamilyAnchor{}, ErrListingIdentity
	}
	if len(family.Members) == 0 || len(family.Members) > 100 {
		return importFamilyAnchor{}, ErrImportSourceIncomplete
	}
	slices.Sort(family.Members)
	for i, id := range family.Members {
		if !importUPID.MatchString(id) {
			return importFamilyAnchor{}, ErrListingIdentity
		}
		if i > 0 && family.Members[i-1] == id {
			return importFamilyAnchor{}, ErrImportSourceIncomplete
		}
	}
	return importFamilyAnchor{first: first, family: family}, nil
}

func verifyImportAliasIdentity(local ImportSourceItem, link importLink, root, merchant, up string, parentLinks []importLink, marketSeller func(string, string) string) error {
	seller := marketSeller(local.Site, local.Logistic)
	if seller == "" || seller != local.Seller.String() || local.Site == "CBT" || local.Site != link.Site ||
		(link.Logistic != "" && local.Logistic != link.Logistic) || !validImportLink(link, local, root, merchant, up) ||
		(local.Siteless != "" && local.Siteless != up) || (up == "" && importUPHint(local)) {
		return ErrListingIdentity
	}
	actualRoot, err := importParent(local)
	if err != nil || actualRoot != root {
		return ErrListingIdentity
	}
	for _, evidence := range parentLinks {
		if evidence.Item == link.Item && (evidence.Site != local.Site ||
			(evidence.Logistic != "" && evidence.Logistic != local.Logistic) ||
			!validImportLink(evidence, local, root, merchant, up)) {
			return ErrListingIdentity
		}
	}
	if up != "" && (!strings.HasPrefix(local.UP, local.Site+"U") || !sellerID.MatchString(strings.TrimPrefix(local.UP, local.Site+"U"))) {
		return ErrImportSourceIncomplete
	}
	return nil
}

func verifyImportAliasSiteUP(local ImportSourceItem, seller string, get importGetter) error {
	var siteUP publicationUP
	if err := get("/user-products/"+local.UP, &siteUP); err != nil {
		return err
	}
	if siteUP.ID != local.UP || siteUP.Seller.String() != seller || !sellerID.MatchString(siteUP.Family.String()) ||
		(local.SiteFamily != "" && local.SiteFamily.String() != siteUP.Family.String()) {
		return ErrListingIdentity
	}
	return nil
}

type importUPMapping struct {
	Item     string       `json:"item_id"`
	UP       string       `json:"user_product_id"`
	ParentUP string       `json:"parent_user_product_id"`
	Owner    json.Number  `json:"owner_id"`
	Site     string       `json:"site_id"`
	Siteless string       `json:"siteless_user_product_id"`
	Links    []importLink `json:"site_items"`
}

func verifyImportUPMapping(m importUPMapping, merchant, id string) error {
	if m.Owner.String() != merchant || m.Site != "CBT" || m.Siteless != id || !listingID.MatchString(m.Item) || !strings.HasPrefix(m.Item, "CBT") {
		return ErrListingIdentity
	}
	if (m.UP != "" && m.UP != expectedCBTParentUPID(id)) || (m.ParentUP != "" && m.ParentUP != expectedCBTParentUPID(id)) {
		return ErrListingIdentity
	}
	return nil
}

func readImportSourceMode(owner, merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter, allowLegacy bool) (ImportSource, error) {
	return readImportSourceWithMode(owner, merchant, markets, scope, child, selected, get, importSourceReadMode{allowLegacy: allowLegacy})
}

type importSourceReadMode struct {
	allowLegacy, batchFamily bool
}

// Only a batch child uses the proof-fed Family allowance. Its actual reads
// still go through the child checkpoint, durable GET and evidence budgets.
func readBatchImportSource(owner, merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter) (ImportSource, error) {
	return readImportSourceWithMode(owner, merchant, markets, scope, child, selected, get, importSourceReadMode{allowLegacy: true, batchFamily: true})
}

func readImportSourceWithMode(owner, merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter, mode importSourceReadMode) (ImportSource, error) {
	anchors, err := readImportSelectionAnchors(merchant, markets, scope, child, selected, get)
	if err != nil {
		return ImportSource{}, err
	}
	item, parent, parentID, siteless := anchors.item, anchors.parent, anchors.parentID, anchors.siteless
	items, loadItem, marketSeller := anchors.items, anchors.loadItem, anchors.marketSeller

	seenItems := map[string]bool{}
	perUPAliasCounts := map[string]int{}
	localUPOwners := map[string]string{}
	rootOwners := map[string]string{}
	readAlias := func(link importLink, root, up string) (ImportSourceAlias, error) {
		// A mapping cannot reuse a site item, even across UP members.
		if seenItems[link.Item] {
			return ImportSourceAlias{}, ErrImportSourceIncomplete
		}
		if mode.batchFamily && up != "" {
			if perUPAliasCounts[up] >= 500 {
				return ImportSourceAlias{}, ErrImportSourceIncomplete
			}
			if len(seenItems) >= importSegmentReads {
				return ImportSourceAlias{}, ErrImportCheckpointLimit
			}
		} else if len(seenItems) >= 500 {
			return ImportSourceAlias{}, ErrImportSourceIncomplete
		}
		local, err := loadItem(link.Item)
		if err != nil {
			return ImportSourceAlias{}, err
		}
		if err := verifyImportAliasIdentity(local, link, root, merchant, up, items[root].Markets, marketSeller); err != nil {
			return ImportSourceAlias{}, err
		}
		if up != "" {
			if previous, ok := localUPOwners[local.UP]; ok && previous != up {
				return ImportSourceAlias{}, ErrListingIdentity
			}
			localUPOwners[local.UP] = up
			if err := verifyImportAliasSiteUP(local, marketSeller(local.Site, local.Logistic), get); err != nil {
				return ImportSourceAlias{}, err
			}
		}
		var desc ImportSourceDescription
		q := url.Values{"site_id": {local.Site}, "logistic_type": {local.Logistic}}
		if err := get("/marketplace/items/"+root+"/description?"+q.Encode(), &desc); err != nil {
			return ImportSourceAlias{}, err
		}
		value := ""
		// Keep all fields; only use non-blank content for the convenience view.
		for _, candidate := range []*string{desc.Plain, desc.Translated, desc.Text} {
			if candidate != nil && strings.TrimSpace(*candidate) != "" {
				value = *candidate
				break
			}
		}
		if desc.Plain == nil && desc.Translated == nil && desc.Text == nil {
			return ImportSourceAlias{}, ErrImportSourceIncomplete
		}
		seenItems[link.Item] = true
		if mode.batchFamily && up != "" {
			perUPAliasCounts[up]++
		}
		return ImportSourceAlias{Item: local, Description: value, DescriptionEvidence: desc, identityLink: link}, nil
	}
	sortAliases := func(aliases []ImportSourceAlias) {
		slices.SortFunc(aliases, func(a, b ImportSourceAlias) int { return strings.Compare(a.Item.ID, b.Item.ID) })
	}
	if siteless == "" {
		if !mode.allowLegacy {
			return ImportSource{}, ErrImportSourceIncomplete
		}
		migration, err := readImportMigration(parent, get)
		if err != nil {
			return ImportSource{}, err
		}
		if migration != nil {
			return resolveMigratedImportMode(owner, merchant, markets, scope, *migration, get, mode.batchFamily)
		}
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
		if err := verifyImportAliasCoverage(parent.Markets, mapping.Markets, markets); err != nil {
			return ImportSource{}, err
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

	familyAnchor, err := readImportFamilyAnchor(merchant, item, parent, siteless, get)
	if err != nil {
		return ImportSource{}, err
	}
	first, family := familyAnchor.first, familyAnchor.family
	familyID := first.Family.String()

	result := ImportSource{Key: ImportSourceKey{owner, merchant, "up", familyID}, RequiresLegacyReconciliation: true}
	selectedVerified := false
	for i, id := range family.Members {
		if i > 0 && family.Members[i-1] == id {
			return ImportSource{}, ErrImportSourceIncomplete
		}
		up := first
		if id != siteless {
			up, err = loadImportUP(merchant, id, get)
			if err != nil {
				return ImportSource{}, err
			}
		}
		if up.Family.String() != familyID {
			return ImportSource{}, ErrListingIdentity
		}
		var mapping []importUPMapping
		if err := get("/marketplace/user-products/"+id+"/mapping", &mapping); err != nil {
			return ImportSource{}, err
		}
		if len(mapping) == 0 {
			return ImportSource{}, ErrImportSourceIncomplete
		}
		variant := ImportSourceVariant{UP: up}
		for _, m := range mapping {
			if err := verifyImportUPMapping(m, merchant, id); err != nil {
				return ImportSource{}, err
			}
			if _, exists := rootOwners[m.Item]; exists {
				return ImportSource{}, ErrListingIdentity
			}
			rootOwners[m.Item] = id
			root, err := loadItem(m.Item)
			if err != nil {
				return ImportSource{}, err
			}
			if root.Site != "CBT" || root.Seller.String() != merchant || (root.Siteless != "" && root.Siteless != id) ||
				(root.UP != "" && root.UP != expectedCBTParentUPID(id)) || (root.Family != "" && root.Family.String() != familyID) {
				return ImportSource{}, ErrListingIdentity
			}
			if hasImportVariations(root.Variations) {
				return ImportSource{}, ErrImportSourceIncomplete
			}
			variant.Parents = append(variant.Parents, root)
			if len(m.Links) == 0 {
				return ImportSource{}, ErrImportSourceIncomplete
			}
			if err := verifyImportAliasCoverage(root.Markets, m.Links, markets); err != nil {
				return ImportSource{}, err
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
		slices.SortFunc(variant.Parents, func(a, b ImportSourceItem) int { return strings.Compare(a.ID, b.ID) })
		sortAliases(variant.Aliases)
		result.Variants = append(result.Variants, variant)
	}
	if !selectedVerified {
		return ImportSource{}, ErrImportSourceIncomplete
	}
	return result, nil
}

// If the parent explicitly provides a marketplace_items array, the mapping
// must cover exactly its aliases in the current verified market scope. Parent
// aliases outside that scope are not required. Every mapping alias must still
// independently resolve to an authorized site/logistic/Seller tuple, even when
// parent evidence is absent or null; a mapping cannot reintroduce an unapproved
// site. Omission/null is not an explicit empty array: the separately verified
// mapping remains the source. readAlias validates the actual child item too.
func verifyImportAliasCoverage(parent, mapping []importLink, markets []Marketplace) error {
	expected := make(map[string]importLink, len(parent))
	for _, link := range parent {
		if !listingID.MatchString(link.Item) || len(link.Site) != 3 ||
			link.Site == "CBT" || !strings.HasPrefix(link.Item, link.Site) {
			return ErrListingIdentity
		}
		if !slices.ContainsFunc(markets, func(m Marketplace) bool {
			return m.SiteID == link.Site && (link.Logistic == "" || m.LogisticType == link.Logistic)
		}) {
			continue
		}
		if _, exists := expected[link.Item]; exists {
			return ErrImportSourceIncomplete
		}
		expected[link.Item] = link
	}
	for _, link := range mapping {
		evidence, exists := expected[link.Item]
		if parent != nil && !exists {
			return ErrImportSourceIncomplete
		}
		if exists && (evidence.Site != link.Site || (evidence.Logistic != "" && link.Logistic != "" && evidence.Logistic != link.Logistic)) {
			return ErrListingIdentity
		}
		if evidence.UP != "" && link.UP != "" && evidence.UP != link.UP {
			return ErrListingIdentity
		}
		// Even if marketplace_items is absent the mapping cannot claim
		// another seller. All supplied IDs must agree on a single scope.
		if !slices.ContainsFunc(markets, func(m Marketplace) bool {
			return m.SiteID == link.Site &&
				(link.Logistic == "" || m.LogisticType == link.Logistic) &&
				(evidence.Logistic == "" || m.LogisticType == evidence.Logistic) &&
				(link.Seller == "" || link.Seller == m.UserID) && (link.SellerID == "" || link.SellerID == m.UserID) &&
				(evidence.Seller == "" || evidence.Seller == m.UserID) && (evidence.SellerID == "" || evidence.SellerID == m.UserID)
		}) {
			return ErrListingIdentity
		}
		delete(expected, link.Item)
	}
	if len(expected) != 0 {
		return ErrImportSourceIncomplete
	}
	return nil
}

func validImportLink(link importLink, item ImportSourceItem, root, merchant, up string) bool {
	return (link.Seller == "" || link.Seller == item.Seller) &&
		(link.SellerID == "" || link.SellerID == item.Seller) &&
		(link.UP == "" || (up != "" && link.UP == item.UP)) &&
		(link.Parent == "" || link.Parent == root) &&
		(link.ParentSeller == "" || link.ParentSeller.String() == merchant) &&
		(link.ParentUP == "" || (up != "" && link.ParentUP == expectedCBTParentUPID(up))) &&
		(link.Siteless == "" || link.Siteless == up)
}
