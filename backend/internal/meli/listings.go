package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var (
	ErrListingSearchInvalid                = errors.New("invalid listing search")
	ErrListingAuthorizationChanged         = errors.New("listing authorization snapshot changed")
	ErrListingReviewChanged                = errors.New("listing review changed or cannot be skipped")
	ErrListingIdentity                     = errors.New("marketplace listing identity mismatch")
	ErrListingTransport                    = errors.New("marketplace listing transport failed")
	ErrListingTokenExpired                 = errors.New("store Access Token expired")
	ErrListingResponse                     = errors.New("unexpected marketplace listing response")
	ErrListingPriceAutomationNotFound      = errors.New("marketplace item has no price automation")
	ErrListingPriceAutomationNotApplicable = errors.New("marketplace item does not support price automation")
	listingID                              = regexp.MustCompile(`^[A-Z]{3}[0-9]{1,30}$`)
	sellerID                               = regexp.MustCompile(`^[0-9]{1,30}$`)
)

type ListingPlatformError int

func (e ListingPlatformError) Error() string {
	return fmt.Sprintf("marketplace listing request returned HTTP %d", e)
}

type ListingScope struct {
	Site     string
	Logistic string
}

type ListingReview struct {
	ListingID string `json:"listing_id,omitempty"`
	Reason    string `json:"reason"`
	Skippable bool   `json:"skippable"`
}

type ListingPage struct {
	Items          []json.RawMessage `json:"items"`
	CBTCategoryIDs []string          `json:"-"`
	HasMore        bool              `json:"has_more"`
	Total          *int64            `json:"total,omitempty"`
	SearchQuery    string            `json:"search_query,omitempty"`
	SearchKind     string            `json:"search_kind,omitempty"`
	SyncedAt       *time.Time        `json:"synced_at"`
}

func (s *Service) listingScope(ctx context.Context, owner, store string, scope ListingScope) (tokenSnapshot, string, error) {
	return listingScopeFromReader(ctx, s.db, owner, store, scope)
}

func listingScopeFromReader(ctx context.Context, q copyTaskReader, owner, store string, scope ListingScope) (tokenSnapshot, string, error) {
	row, err := snapshotFromReader(ctx, q, owner, store)
	if err != nil {
		return row, "", err
	}
	if err := tokenStatusError(row.status); err != nil {
		return row, "", err
	}
	if scope.Site == "CBT" && scope.Logistic == "" {
		return row, row.sellerID, nil
	}
	if row.marketsStatus == "verified" && scope.Logistic != "" {
		var markets []Marketplace
		if err := json.Unmarshal(row.marketsJSON, &markets); err != nil {
			return row, "", err
		}
		var child string
		for _, market := range markets {
			if market.SiteID != scope.Site || market.LogisticType != scope.Logistic {
				continue
			}
			if child != "" || !sellerID.MatchString(market.UserID.String()) {
				return row, "", ErrSiteNotAuthorized
			}
			child = market.UserID.String()
		}
		if child != "" {
			return row, child, nil
		}
	}
	return row, "", ErrSiteNotAuthorized
}

const ListingPageSize = 20

func (s *Service) ListPublished(ctx context.Context, owner, store string, scope ListingScope, offset int, includeTotal ...bool) (ListingPage, error) {
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return ListingPage{}, err
	}
	return s.listPublishedFromSnapshot(ctx, owner, store, scope, offset, row, seller, includeTotal...)
}

func (s *Service) listPublishedFromSnapshot(ctx context.Context, owner, store string, scope ListingScope, offset int, row tokenSnapshot, seller string, includeTotal ...bool) (ListingPage, error) {
	return s.listPublishedFiltered(ctx, owner, store, scope, offset, row, seller, "", len(includeTotal) > 0 && includeTotal[0], false)
}

// SearchPublished only searches already cached listings in the selected authorization scope.
func (s *Service) SearchPublished(ctx context.Context, owner, store string, scope ListingScope, offset int, query string, includeTotal bool) (ListingPage, error) {
	query = strings.TrimSpace(query)
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) > 120 || strings.ContainsRune(query, 0) ||
		(strings.HasPrefix(strings.ToLower(query), "sku:") && strings.TrimSpace(query[4:]) == "") {
		return ListingPage{}, ErrListingSearchInvalid
	}
	if query == "" {
		return s.ListPublished(ctx, owner, store, scope, offset, includeTotal)
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	row, seller, err := s.listingScope(bounded, owner, store, scope)
	if err != nil {
		return ListingPage{}, err
	}
	if listingID.MatchString(strings.ToUpper(query)) && strings.HasPrefix(strings.ToUpper(query), scope.Site) {
		// Prefer an actual listing ID, but do not lose SKU strings shaped like IDs.
		// The exact probe uses the scoped primary key and is bounded by the same deadline.
		exact, err := s.listPublishedFiltered(bounded, owner, store, scope, offset, row, seller, query, true, true)
		if err != nil {
			return ListingPage{}, err
		}
		if exact.Total != nil && *exact.Total > 0 {
			if !includeTotal {
				exact.Total = nil
			}
			return exact, nil
		}
	}
	return s.listPublishedFiltered(bounded, owner, store, scope, offset, row, seller, query, includeTotal, false)
}

func (s *Service) listPublishedFiltered(ctx context.Context, owner, store string, scope ListingScope, offset int, row tokenSnapshot, seller, query string, wantTotal, exactID bool) (ListingPage, error) {
	page := ListingPage{Items: []json.RawMessage{}, SearchQuery: query}
	predicate := ""
	args := []any{store, owner, scope.Site, scope.Logistic, offset, ListingPageSize + 1, row.marketsJSON, row.marketsStatus, seller, row.accessCipher, row.expires, wantTotal}
	if query != "" {
		if exactID {
			// Full ID uses existing scoped primary key, no JSON scan.
			page.SearchKind = "id"
			predicate = " AND l.listing_id=$13"
			args = append(args, strings.ToUpper(query))
		} else {
			// Shared predicate for count and page. Literal strings only.
			page.SearchKind = "all"
			term := query
			predicate = " AND ("
			if strings.HasPrefix(strings.ToLower(query), "sku:") {
				page.SearchKind = "sku"
				term = strings.TrimSpace(query[4:])
			} else {
				predicate += `
			  strpos(lower(l.listing_id),lower($13))>0
			  OR (jsonb_typeof(l.details->'title')='string' AND strpos(lower(l.details->>'title'),lower($13))>0)
			  OR (jsonb_typeof(l.details->'family_name')='string' AND strpos(lower(l.details->>'family_name'),lower($13))>0)
			  OR `
			}
			predicate += `EXISTS (
			    SELECT 1 FROM (
			      SELECT l.details->'seller_custom_field' AS sku
			      UNION ALL SELECT a->'value_name'
			        FROM jsonb_array_elements(CASE WHEN jsonb_typeof(l.details->'attributes')='array' THEN l.details->'attributes' ELSE '[]'::jsonb END) a
			        WHERE a->>'id'='SELLER_SKU'
			      UNION ALL SELECT v->'seller_custom_field'
			        FROM jsonb_array_elements(CASE WHEN jsonb_typeof(l.details->'variations')='array' THEN l.details->'variations' ELSE '[]'::jsonb END) v
			      UNION ALL SELECT a->'value_name'
			        FROM jsonb_array_elements(CASE WHEN jsonb_typeof(l.details->'variations')='array' THEN l.details->'variations' ELSE '[]'::jsonb END) v
			        CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(v->'attributes')='array' THEN v->'attributes' ELSE '[]'::jsonb END) a
			        WHERE a->>'id'='SELLER_SKU'
			    ) evidence WHERE jsonb_typeof(sku)='string' AND strpos(lower(sku #>> '{}'),lower($13))>0
			  )
			)`
			args = append(args, term)
		}
	}
	// Recheck the connection in the same SQL statement that reads its private rows.
	rows, err := s.db.Query(ctx, `SELECT sync.synced_at, item.details,
        CASE WHEN c.operations_enabled AND c.access_token_ciphertext=$10 AND c.access_token_expires_at=$11
          AND c.access_token_expires_at>statement_timestamp() THEN notice.listing_patch END,
        CASE WHEN $3='CBT' THEN item.details->>'category_id' ELSE parent.details->>'category_id' END,
        CASE WHEN $12::boolean THEN (
          SELECT count(*) FROM app.meli_published_listings l
          WHERE (l.store_id,l.site_id,l.logistic_type)=($1::uuid,$3,$4)
          AND l.seller_id=$9`+predicate+`
        ) END
      FROM app.meli_store_connections c
      LEFT JOIN app.meli_listing_syncs sync ON (sync.store_id,sync.site_id,sync.logistic_type,sync.seller_id)=(c.id,$3,$4,$9)
      LEFT JOIN LATERAL (
        SELECT details || jsonb_strip_nulls(jsonb_build_object('detail_unavailable_at',detail_unavailable_at)) AS details, listing_id
        FROM app.meli_published_listings l
        WHERE (store_id,site_id,logistic_type)=(c.id,$3,$4)
          AND seller_id=$9`+predicate+`
        ORDER BY listing_id OFFSET $5 LIMIT $6
      ) item ON true
      LEFT JOIN app.meli_item_notifications notice ON (notice.store_id,notice.owner_user_id,notice.parent_seller_id,notice.site_id,notice.seller_id,notice.item_id)=(c.id,c.owner_user_id,c.seller_id,$3,$9,item.listing_id)
      LEFT JOIN app.meli_published_listings parent
        ON $3<>'CBT' AND item.details->>'detail_unavailable_at' IS NULL
        AND (parent.store_id,parent.site_id,parent.logistic_type)=(c.id,'CBT','')
        AND parent.seller_id=c.seller_id AND parent.detail_unavailable_at IS NULL
        AND parent.listing_id=COALESCE(
          CASE WHEN item.details->>'cbt_item_id' ~ '^CBT[0-9]{1,30}$' THEN item.details->>'cbt_item_id' END,
          CASE WHEN item.details->>'parent_item_id' ~ '^CBT[0-9]{1,30}$' THEN item.details->>'parent_item_id' END)
      WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid AND c.status='connected'
        AND c.marketplaces=$7::jsonb AND c.marketplaces_status=$8
      ORDER BY item.listing_id`, args...)
	if err != nil {
		return ListingPage{}, err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var detail, noticePatch json.RawMessage
		var cbtCategoryID *string
		if err = rows.Scan(&page.SyncedAt, &detail, &noticePatch, &cbtCategoryID, &page.Total); err != nil {
			return ListingPage{}, err
		}
		found = true
		if detail != nil {
			page.Items = append(page.Items, overlayListingNotice(detail, noticePatch, row, scope, seller))
			categoryID := ""
			if cbtCategoryID != nil {
				categoryID = *cbtCategoryID
			}
			page.CBTCategoryIDs = append(page.CBTCategoryIDs, categoryID)
		}
	}
	if err = rows.Err(); err != nil {
		return ListingPage{}, err
	}
	if !found {
		return ListingPage{}, ErrListingAuthorizationChanged
	}
	if len(page.Items) > ListingPageSize {
		page.HasMore = true
		page.Items = page.Items[:ListingPageSize]
		page.CBTCategoryIDs = page.CBTCategoryIDs[:ListingPageSize]
	}
	return page, nil
}

type ListingInterruption struct {
	Code           string `json:"code"`
	PlatformStatus int    `json:"platform_status,omitempty"`
	Retryable      bool   `json:"retryable"`
}

func (e *ListingInterruption) Error() string { return e.Code }

func listingInterruption(err error) *ListingInterruption {
	var remote ListingPlatformError
	switch {
	case errors.Is(err, ErrListingIdentity):
		return &ListingInterruption{Code: "listing_identity_mismatch"}
	case errors.Is(err, context.DeadlineExceeded):
		return &ListingInterruption{Code: "listing_timeout", Retryable: true}
	case errors.Is(err, ErrListingTransport):
		return &ListingInterruption{Code: "listing_transport", Retryable: true}
	case errors.As(err, &remote):
		e := &ListingInterruption{Code: "listing_platform_error", PlatformStatus: int(remote)}
		switch {
		case remote == 401 || remote == 403:
			e.Code = "listing_platform_auth"
		case remote == 429:
			e.Code, e.Retryable = "listing_rate_limited", true
		case remote >= 500:
			e.Retryable = true
		}
		return e
	default:
		return &ListingInterruption{Code: "listing_invalid_response"}
	}
}

func mergePartialListing(previous, incoming json.RawMessage) (json.RawMessage, error) {
	var old, patch map[string]any
	for _, doc := range []struct {
		raw    json.RawMessage
		fields *map[string]any
	}{{previous, &old}, {incoming, &patch}} {
		decoder := json.NewDecoder(bytes.NewReader(doc.raw))
		decoder.UseNumber()
		if err := decoder.Decode(doc.fields); err != nil {
			return nil, err
		}
	}
	return json.Marshal(mergeListingFields(old, patch))
}

func mergeListingFields(old, patch map[string]any) map[string]any {
	for key, value := range patch {
		if value == nil {
			continue
		}
		switch next := value.(type) {
		case map[string]any:
			if previous, ok := old[key].(map[string]any); ok {
				value = mergeListingFields(previous, next)
			}
		case []any:
			// Empty arrays are explicit. Nonempty collections merge by ID.
			switch key {
			case "pictures", "attributes", "variations", "attribute_combinations":
				if previous, ok := old[key].([]any); ok && len(next) > 0 {
					value = mergeListingEntries(previous, next)
				}
			}
		}
		old[key] = value
	}
	return old
}

func mergeListingEntries(previous, next []any) []any {
	indexes := make(map[string]int, len(previous))
	for i, entry := range previous {
		if id, ok := listingEntryID(entry); ok {
			indexes[id] = i
		}
	}
	for _, entry := range next {
		id, ok := listingEntryID(entry)
		if !ok {
			// A partial entry without a stable key cannot safely replace another.
			continue
		}
		if index, exists := indexes[id]; exists {
			previous[index] = mergeListingFields(previous[index].(map[string]any), entry.(map[string]any))
		} else {
			indexes[id] = len(previous)
			previous = append(previous, entry)
		}
	}
	return previous
}

func listingEntryID(entry any) (string, bool) {
	fields, ok := entry.(map[string]any)
	if !ok {
		return "", false
	}
	switch id := fields["id"].(type) {
	case string:
		return id, id != ""
	case json.Number:
		return id.String(), id != ""
	default:
		return "", false
	}
}

func (s *Service) fetchListingDetail(ctx context.Context, token, seller string, scope ListingScope, id string, timing *listingGETTiming) (listingDetail, string, error) {
	var body json.RawMessage
	status, err := s.listingGET(ctx, token, "/marketplace/items/"+id+"?include_attributes=all", &body, timing)
	if errors.Is(err, ErrListingResponse) {
		return listingDetail{}, "detail_payload_unreadable", err
	}
	if err != nil {
		return listingDetail{}, "", err
	}
	started := time.Now()
	defer func() { timing.decode += time.Since(started) }()
	// Verify identity independently of the rest of the payload before classifying a skippable error.
	var identity struct {
		ID       string      `json:"id"`
		Site     string      `json:"site_id"`
		Seller   json.Number `json:"seller_id"`
		Logistic string      `json:"user_logistic_type"`
	}
	if json.Unmarshal(body, &identity) != nil || identity.ID != id || identity.Site != scope.Site ||
		identity.Seller.String() != seller || (scope.Logistic != "" && identity.Logistic != "" && identity.Logistic != scope.Logistic) {
		return listingDetail{}, "detail_identity_mismatch", ErrListingIdentity
	}
	var item listingDetail
	if json.Unmarshal(body, &item) != nil || !validDetailFieldShapes(item) {
		return listingDetail{}, "detail_field_format", ErrListingResponse
	}
	item.NetProceeds = confirmedHistoryProceeds(item, status)
	item.Partial = status == http.StatusPartialContent
	item.CatalogEvidence = cachedCatalogEvidence(status, scope, id, seller, body)
	if item.CatalogEvidence != "unknown" {
		item.CatalogObservedAt = catalogObservedAt(time.Now().UTC().Format(time.RFC3339))
	}
	return item, "", nil
}

func validDetailFieldShapes(item listingDetail) bool {
	fields := []struct {
		raw   json.RawMessage
		first string
	}{
		{item.Price, "-0123456789"}, {item.Stock, "-0123456789"},
		{item.Currency, "\""}, {item.SKU, "\""}, {item.Pictures, "["},
		{item.Attributes, "["}, {item.Variations, "["}, {item.Markets, "["},
	}
	for _, field := range fields {
		value := bytes.TrimSpace(field.raw)
		if len(value) > 0 && !bytes.Equal(value, []byte("null")) && !strings.ContainsRune(field.first, rune(value[0])) {
			return false
		}
	}
	return true
}

type listingDetail struct {
	CatalogEvidence   catalogEvidence   `json:"una_catalog_evidence,omitempty"`
	CatalogObservedAt catalogObservedAt `json:"una_catalog_observed_at"`

	Partial        bool            `json:"partial"`
	SitelessID     *string         `json:"siteless_user_product_id,omitempty"`
	SitelessFamily *json.Number    `json:"siteless_family_id,omitempty"`
	ID             string          `json:"id"`
	Site           string          `json:"site_id"`
	Seller         json.Number     `json:"seller_id"`
	Logistic       string          `json:"user_logistic_type,omitempty"`
	Global         string          `json:"cbt_item_id,omitempty"`
	Parent         string          `json:"parent_item_id,omitempty"`
	UserProduct    *string         `json:"user_product_id,omitempty"`
	Family         *json.Number    `json:"family_id,omitempty"`
	FamilyName     *string         `json:"family_name,omitempty"`
	Title          *string         `json:"title,omitempty"`
	Category       *string         `json:"category_id,omitempty"`
	Price          json.RawMessage `json:"price,omitempty"`
	Currency       json.RawMessage `json:"currency_id,omitempty"`
	Stock          json.RawMessage `json:"available_quantity,omitempty"`
	Status         *string         `json:"status,omitempty"`
	SubStatus      json.RawMessage `json:"sub_status,omitempty"`
	LastUpdated    *string         `json:"last_updated,omitempty"`
	Thumbnail      *string         `json:"secure_thumbnail,omitempty"`
	// No omitempty: nil -> null preserves prior evidence; [] explicitly clears.
	// Auxiliary tag shape drift must not invalidate the primary item detail.
	Tags       listingTags     `json:"tags"`
	SKU        json.RawMessage `json:"seller_custom_field,omitempty"`
	Pictures   json.RawMessage `json:"pictures,omitempty"`
	Attributes json.RawMessage `json:"attributes,omitempty"`
	Variations json.RawMessage `json:"variations,omitempty"`
	Markets    json.RawMessage `json:"marketplace_items,omitempty"`
	// Auxiliary facts from the same authorized item GET; malformed values
	// are ignored rather than aborting an otherwise valid synchronization.
	SoldQuantity publicationHistoryCount     `json:"sold_quantity,omitempty"`
	NetProceeds  *publicationHistoryProceeds `json:"net_proceeds,omitempty"`
}

// listingTags accepts only affirmative strings from malformed arrays. A mixed
// array without a positive automation marker is inconclusive, not a clear.
type listingTags []string

func (tags *listingTags) UnmarshalJSON(data []byte) error {
	*tags = nil
	var entries []json.RawMessage
	if json.Unmarshal(data, &entries) != nil || entries == nil {
		return nil
	}
	values := make(listingTags, 0, len(entries))
	complete, positive := true, false
	for _, entry := range entries {
		var value string
		if len(entry) == 0 || entry[0] != '"' || json.Unmarshal(entry, &value) != nil {
			complete = false
			continue
		}
		values = append(values, value)
		positive = positive || value == "dynamic_standard_price"
	}
	if complete || positive {
		*tags = values
	}
	return nil
}

type listingGETTiming struct {
	request, body, decode, gateWait time.Duration
	failedPhase                     string
	retryAfter                      string
	httpStatus                      int
	contentRange                    bool
}

func (timing listingGETTiming) attrs(ctx context.Context) []any {
	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline)
	return []any{
		"request_to_headers_or_error_ms", timing.request.Milliseconds(), "body_read_ms", timing.body.Milliseconds(),
		"json_decode_ms", timing.decode.Milliseconds(), "worker_gate_wait_ms", timing.gateWait.Milliseconds(), "failed_phase", timing.failedPhase,
		"platform_budget_remaining_ms", max(0, remaining.Milliseconds()),
		"platform_budget_exhausted", remaining <= 0,
	}
}

// A scoped read can revalidate its exact authorization at the dispatch
// boundary after pacing, without holding a transaction across HTTP.
type listingReadPermitKey struct{}
type listingReadPermit func(context.Context) error

func (s *Service) listingGET(ctx context.Context, token, path string, target any, timing *listingGETTiming) (int, error) {
	return s.listingGETWithClient(ctx, s.client, token, path, target, timing)
}

// The copy-worker isolation caller supplies a one-shot HTTP client. The
// normal listing/order paths retain the original configured client.
func (s *Service) listingGETWithClient(ctx context.Context, client *http.Client, token, path string, target any, timing *listingGETTiming) (int, error) {
	traceTiming := timing != nil
	if timing == nil {
		timing = &listingGETTiming{}
	}
	if isListingWorkerRequest(ctx) {
		release, waited, gateErr := s.listingWorkerRequests.acquire(ctx)
		timing.gateWait = waited
		if gateErr != nil {
			timing.failedPhase = "worker_request_gate"
			return 0, gateErr
		}
		defer release()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.apiURL+path, nil)
	if err != nil {
		return 0, ErrListingResponse
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if strings.HasPrefix(path, "/user-products/") || strings.Contains(path, "/user-products-families/") {
		req.Header.Set("X-API-Version", "2")
	}
	if _, localProceeds := target.(*localProceedsItem); localProceeds || strings.HasPrefix(path, "/marketplace/shipments/") {
		req.Header.Set("x-format-new", "true")
	}
	if (strings.HasPrefix(path, "/shipments/") && strings.HasSuffix(path, "/orders")) ||
		(strings.HasPrefix(path, "/orders/") && strings.HasSuffix(path, "/shipments")) {
		req.Header.Set("X-New-Domain", "true")
	}
	var written atomic.Bool
	if traceTiming {
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) { written.Store(info.Err == nil) },
		}))
	}
	// Controlled copy already owns a durable per-send permit. Do not turn a
	// committed slot into an artificial UNKNOWN by checking a second policy here.
	if copyWorkerEpochFromContext(ctx) == nil {
		if permit, ok := ctx.Value(listingReadPermitKey{}).(listingReadPermit); ok {
			if err := permit(ctx); err != nil {
				return 0, err
			}
		} else if err := s.checkStoreReadPermit(ctx); err != nil {
			// Preserve all shared reader contracts. Only receipt recovery may
			// distinguish this local failure that provably preceded client.Do.
			if ctx.Value(replyRecoveryReadKey{}) == true && !errors.Is(err, ErrStoreOperationsPaused) && !errors.Is(err, ErrStoreMessagesPaused) && !errors.Is(err, ErrStoreNotFound) {
				return 0, errReplyRecoveryReadNotDispatched
			}
			return 0, err
		}
	}
	// Only admitted calls spend a billing attempt. Keep any earlier sent marker.
	markBillingRequest(ctx)
	// Do includes connection setup or reuse and ends at response headers or an error.
	started := time.Now()
	resp, err := client.Do(req)
	timing.request = time.Since(started)
	if err != nil {
		timing.failedPhase = "request_transport"
		if written.Load() {
			timing.failedPhase = "response_headers"
		}
		return 0, listingReadError(ctx, err)
	}
	defer resp.Body.Close()
	timing.httpStatus = resp.StatusCode
	timing.contentRange = resp.Header.Get("Content-Range") != ""
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		timing.failedPhase = "http_status"
		// Only the two documented 404 codes are definitive automation outcomes.
		if resp.StatusCode == http.StatusNotFound &&
			strings.HasPrefix(path, "/marketplace/items/") && strings.HasSuffix(path, "/prices/automate") {
			const maxAutomationErrorBody = 16 << 10
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxAutomationErrorBody+1))
			var envelope struct {
				Error string `json:"error"`
			}
			if readErr == nil && len(data) <= maxAutomationErrorBody &&
				json.Unmarshal(data, &envelope) == nil {
				switch envelope.Error {
				case "automation_not_found":
					return resp.StatusCode, ErrListingPriceAutomationNotFound
				case "item_not_found":
					return resp.StatusCode, ErrListingPriceAutomationNotApplicable
				}
			}
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			timing.retryAfter = resp.Header.Get("Retry-After")
			if isListingWorkerRequest(ctx) {
				s.listingWorkerRequests.cooldown(timing.retryAfter)
			}
		}
		// Only claim-action preflight/readback opts into the bounded Model 6
		// classifier. Other GET callers retain the generic status contract.
		if resp.StatusCode == http.StatusForbidden && ctx.Value(claimActionReadKey{}) == true &&
			strings.HasPrefix(path, "/marketplace/v2/claims/") {
			const maxClaimErrorBody = 8192
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxClaimErrorBody+1))
			if readErr == nil && len(data) <= maxClaimErrorBody && claimModel6Forbidden(data) {
				return resp.StatusCode, ErrClaimActionRestricted
			}
		}
		// UPTIN migration pending is a narrow source-specific 400, not a
		// generic retryable platform response. Do not retain the remote body.
		if resp.StatusCode == http.StatusBadRequest && isImportMigrationPath(path) {
			const maxMigrationErrorBody = 16 << 10
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMigrationErrorBody+1))
			if readErr == nil && len(data) <= maxMigrationErrorBody {
				if pending := classifyImportMigrationWait(path, resp.StatusCode, data, resp.Header.Get("Retry-After"), time.Now()); pending != nil {
					return resp.StatusCode, pending
				}
			}
		}
		// CBT Billing can wrap its own upstream 429 in HTTP 400. Recognize
		// only the observed endpoint-specific marker, never expose the body.
		if resp.StatusCode == http.StatusBadRequest && strings.HasPrefix(path, "/billing/integration/group/ML/order/details?") {
			const maxErrorBody = 16 << 10
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
			if readErr == nil && len(data) <= maxErrorBody && strings.Contains(string(data), "[REPORTING_CORE_API][ML_DETAILS_BY_ORDER][429]") {
				timing.retryAfter = resp.Header.Get("Retry-After")
				if timing.retryAfter == "" {
					timing.retryAfter = "60"
				}
				return http.StatusTooManyRequests, ListingPlatformError(http.StatusTooManyRequests)
			}
		}
		return resp.StatusCode, ListingPlatformError(resp.StatusCode)
	}
	const maxBody = 2 << 20
	started = time.Now()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	timing.body = time.Since(started)
	if err != nil {
		timing.failedPhase = "response_body"
		return resp.StatusCode, listingReadError(ctx, err)
	}
	if len(data) > maxBody {
		timing.failedPhase = "response_body"
		return resp.StatusCode, ErrListingResponse
	}
	started = time.Now()
	err = json.Unmarshal(data, target)
	timing.decode = time.Since(started)
	if err != nil {
		timing.failedPhase = "json_decode"
		return resp.StatusCode, ErrListingResponse
	}
	return resp.StatusCode, nil
}

func listingReadError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return ErrListingTransport
}
