package meli

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Only the documented passive numeric fields join the existing synchronized
// listing snapshot. Unknown/malformed optional values never poison a normal
// listing GET or persist a raw provider object.
type publicationHistoryCount string

func (n *publicationHistoryCount) UnmarshalJSON(raw []byte) error {
	*n = publicationHistoryCount(historyCount(raw))
	return nil
}
func (n publicationHistoryCount) MarshalJSON() ([]byte, error) {
	if string(n) == "" {
		return []byte("null"), nil
	}
	return []byte(n), nil
}

type publicationHistoryProceeds struct {
	Amount   json.Number `json:"amount,omitempty"`
	Currency string      `json:"currency_id,omitempty"`
}

func (p *publicationHistoryProceeds) UnmarshalJSON(raw []byte) error {
	*p = publicationHistoryProceeds{}
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) == nil {
		amount := historyAmount(values["amount"])
		if amount != "" && historyText(values["currency_id"], 3) == "USD" {
			p.Amount = json.Number(amount)
			p.Currency = "USD"
		}
	}
	return nil
}

// Require all of the net-proceeds evidence in the same successful item
// response; a later cache merge may retain old tags from a partial payload.
func confirmedHistoryProceeds(item listingDetail, status int) *publicationHistoryProceeds {
	if status != http.StatusOK || item.Status == nil || *item.Status != "active" ||
		!slices.Contains(item.Tags, "net_proceeds_prices") || slices.Contains(item.Tags, "dynamic_standard_price") ||
		item.NetProceeds == nil || item.NetProceeds.Currency != "USD" || item.NetProceeds.Amount.String() == "" {
		return nil
	}
	return item.NetProceeds
}
func historyCount(raw json.RawMessage) string {
	v := string(raw)
	if v == "" || len(v) > 10 || (len(v) > 1 && v[0] == '0') {
		return ""
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return ""
		}
	}
	if _, err := strconv.ParseUint(v, 10, 31); err != nil {
		return ""
	}
	return v
}
func historyAmount(raw json.RawMessage) string {
	v := string(raw)
	if !orderAmountPattern.MatchString(v) {
		return ""
	}
	return v
}
func historyText(raw json.RawMessage, max int) string {
	var v string
	if json.Unmarshal(raw, &v) != nil || len(v) > max {
		return ""
	}
	return v
}

// History has per-attempt, per-verified-item evidence, not current prices for
// the entire Family. It never guesses a marketplace listing from product/SKU
// names or imports a cost, target net proceeds or order amount.
type PublicationHistoryItem struct {
	ListingID      string `json:"listing_id"`
	SKU            string `json:"sku"`
	CacheConfirmed bool   `json:"cache_confirmed"`
	Thumbnail      string `json:"thumbnail,omitempty"`
	Price          string `json:"price,omitempty"`
	Currency       string `json:"currency_id,omitempty"`
	Stock          string `json:"available_quantity,omitempty"`
	Sold           string `json:"sold_quantity,omitempty"`
	NetUSD         string `json:"net_proceeds_usd,omitempty"`
	LastUpdated    string `json:"listing_last_updated,omitempty"`
}
type PublicationHistoryRecord struct {
	PublicationRecord
	MarketItems []PublicationHistoryItem `json:"market_items,omitempty"`
}

func historyItem(item, sku string, raw json.RawMessage) PublicationHistoryItem {
	row := PublicationHistoryItem{ListingID: item, SKU: sku}
	if len(raw) == 0 {
		return row
	}
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil || values == nil {
		return row
	}
	row.CacheConfirmed = true
	for _, candidate := range []json.RawMessage{values["secure_thumbnail"], values["picture"]} {
		image := historyText(candidate, 2048)
		if orderImageURLAllowed(image) {
			row.Thumbnail = image
			break
		}
	}
	currency := historyText(values["currency_id"], 3)
	if len(currency) == 3 && strings.Trim(currency, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" {
		if price := historyAmount(values["price"]); price != "" {
			row.Price, row.Currency = price, currency
		}
	}
	row.Stock = historyCount(values["available_quantity"])
	row.Sold = historyCount(values["sold_quantity"])
	// This is only the observed listing's platform net proceeds. Its amount
	// is not realized profit, buyer price, or permission to execute a write.
	var tags []string
	var proceeds publicationHistoryProceeds
	if historyText(values["status"], 32) == "active" && json.Unmarshal(values["tags"], &tags) == nil &&
		slices.Contains(tags, "net_proceeds_prices") && !slices.Contains(tags, "dynamic_standard_price") &&
		json.Unmarshal(values["net_proceeds"], &proceeds) == nil && proceeds.Currency == "USD" {
		row.NetUSD = proceeds.Amount.String()
	}
	if v := historyText(values["last_updated"], 64); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			row.LastUpdated = t.Format(time.RFC3339Nano)
		}
	}
	return row
}

// A partial notice cannot establish buyer price or net proceeds. Reuse the
// exact same current mapping/logistic proof as the published-list overlay,
// but withhold the cached market facts whenever any valid notice field has
// not been superseded by a strictly newer full-detail source timestamp.
func historyNoticeUncovered(raw, marketsJSON json.RawMessage, record PublicationRecord, detailTime string) bool {
	if len(raw) == 0 {
		return false
	}
	var markets []Marketplace
	var p listingNoticePatch
	if json.Unmarshal(marketsJSON, &markets) != nil || json.Unmarshal(raw, &p) != nil ||
		p.Logistics != record.Logistic || p.Mapping != listingNoticeMapping(marketsJSON) ||
		listingNoticeScope(AuthorizedStore{SellerID: record.ParentSeller, Markets: markets},
			marketplaceStatusNotice{site: record.Site, sourceSeller: record.SiteSeller, seller: record.SiteSeller, logistic: record.Logistic}) != record.Logistic {
		return false
	}
	timestamp, parseErr := time.Parse(time.RFC3339, detailTime)
	for _, key := range []string{"status", "available_quantity", "sub_status"} {
		f, ok := p.Fields[key]
		if !ok || f.At.IsZero() {
			continue
		}
		switch key {
		case "status":
			v := historyText(f.Value, 80)
			if v == "" || !ValidOrderStatus(v) {
				continue
			}
		case "available_quantity":
			if historyCount(f.Value) == "" {
				continue
			}
		case "sub_status":
			var v []string
			if json.Unmarshal(f.Value, &v) != nil || v == nil || len(strings.Join(v, ",")) > 160 ||
				slices.ContainsFunc(v, func(s string) bool { return !itemSubStatus.MatchString(s) }) {
				continue
			}
		}
		if parseErr != nil || timestamp.IsZero() || !f.At.Before(timestamp) {
			return true
		}
	}
	return false
}

func (s *Service) PublicationHistoryWithItems(ctx context.Context, owner, query, state string, offset int) ([]PublicationHistoryRecord, error) {
	records, err := s.PublicationHistory(ctx, owner, query, state, offset)
	if err != nil {
		return nil, err
	}
	out := make([]PublicationHistoryRecord, len(records))
	ids := make([]string, 0, len(records))
	byID := make(map[string]int, len(records))
	for n, r := range records {
		out[n].PublicationRecord = r
		if r.State == "success" && r.ScopeCurrent {
			ids = append(ids, r.RequestID)
			byID[r.RequestID] = n
		}
	}
	if len(ids) == 0 {
		return out, nil
	}

	// One bounded local read per page. Repeat owner/parent/child/logistic/
	// current scope checks in the SAME statement as the cached item read.
	// A successful attempt is immutable evidence, but old scope may no longer
	// be authorized. A per-item cache must independently match exact identity.
	rows, err := s.db.Query(ctx, publicationHistoryItemsSQL, owner, ids)
	if err != nil {
		// Optional item facts cannot erase the durable submission history.
		return out, nil
	}
	withoutItems := func() ([]PublicationHistoryRecord, error) {
		for n := range out {
			out[n].MarketItems = nil
		}
		return out, nil
	}
	defer rows.Close()
	invalid := map[string]bool{}
	seen := map[string]map[string]bool{}
	for rows.Next() {
		var request, item, sku string
		var scopeVerified bool
		var raw, notice, markets json.RawMessage
		if err = rows.Scan(&request, &item, &sku, &scopeVerified, &raw, &notice, &markets); err != nil {
			return withoutItems()
		}
		idx, ok := byID[request]
		if !ok {
			continue
		}
		record := &out[idx]
		if seen[request] == nil {
			seen[request] = map[string]bool{}
		}
		if !scopeVerified || !listingID.MatchString(item) || !strings.HasPrefix(item, record.Site) ||
			strings.TrimSpace(sku) == "" || len(sku) > 480 || seen[request][item] || len(record.MarketItems) >= 100 {
			invalid[request] = true
			continue
		}
		seen[request][item] = true
		detail := historyItem(item, sku, raw)
		if detail.CacheConfirmed && historyNoticeUncovered(notice, markets, record.PublicationRecord, detail.LastUpdated) {
			// Keep only the durable attempt identity. Do not mislabel a
			// partial notification's old price/net/stock as current facts.
			detail = PublicationHistoryItem{ListingID: item, SKU: sku}
		}
		record.MarketItems = append(record.MarketItems, detail)
	}
	if err = rows.Err(); err != nil {
		return withoutItems()
	}
	for request, idx := range byID {
		if invalid[request] {
			out[idx].MarketItems = nil
		}
	}
	return out, nil
}

const publicationHistoryItemsSQL = `SELECT a.request_id::text,
 COALESCE(i.verified_listing->>'ItemID',''),i.seller_sku,
 COALESCE(i.verified_listing->'Scope'->>'ParentSellerID'=a.parent_seller_id
 AND i.verified_listing->'Scope'->>'SiteSellerID'=a.site_seller_id
 AND i.verified_listing->'Scope'->>'Site'=a.site_id
 AND i.verified_listing->'Scope'->>'Logistic'=a.logistic_type
 AND i.verified_listing->>'SKU'=i.seller_sku
 AND i.verified_listing->>'ItemID' ~ ('^'||a.site_id||'[1-9][0-9]{0,29}$')
 AND i.verified_listing->>'SiteUPID' ~ ('^'||a.site_id||'U[1-9][0-9]{0,29}$'),false),
 CASE WHEN l.listing_id IS NULL THEN NULL ELSE jsonb_build_object(
 'secure_thumbnail',CASE WHEN octet_length(l.details->>'secure_thumbnail')<=2048 THEN l.details->'secure_thumbnail' END,
 'picture',CASE WHEN octet_length(l.details->'pictures'->0->>'secure_url')<=2048 THEN l.details->'pictures'->0->'secure_url' END,
 'price',CASE WHEN octet_length(l.details->>'price')<=25 THEN l.details->'price' END,
 'currency_id',CASE WHEN octet_length(l.details->>'currency_id')=3 THEN l.details->'currency_id' END,
 'available_quantity',CASE WHEN octet_length(l.details->>'available_quantity')<=10 THEN l.details->'available_quantity' END,
 'sold_quantity',CASE WHEN octet_length(l.details->>'sold_quantity')<=10 THEN l.details->'sold_quantity' END,
 'status',CASE WHEN octet_length(l.details->>'status')<=32 THEN l.details->'status' END,
 'tags',CASE WHEN octet_length((l.details->'tags')::text)<=2048 THEN l.details->'tags' END,
 'net_proceeds',CASE WHEN octet_length((l.details->'net_proceeds')::text)<=256 THEN l.details->'net_proceeds' END,
 'last_updated',CASE WHEN octet_length(l.details->>'last_updated')<=64 THEN l.details->'last_updated' END) END,
 CASE WHEN c.operations_enabled AND octet_length(c.access_token_ciphertext)>0
 AND c.access_token_expires_at>statement_timestamp() AND octet_length(notice.listing_patch::text)<=4096
 THEN notice.listing_patch END,
 c.marketplaces
 FROM app.cbt_publication_attempts a
 JOIN app.meli_store_connections c ON c.id=a.store_id AND c.owner_user_id=a.owner_user_id
 JOIN app.own_products p ON p.id=a.own_product_id AND p.owner_user_id=a.owner_user_id
 JOIN LATERAL (
   SELECT variant_key,seller_sku,verified_listing FROM app.cbt_publication_identities i
    WHERE i.request_id=a.request_id AND i.store_id=a.store_id ORDER BY variant_key LIMIT 101
 ) i ON true
 LEFT JOIN app.meli_published_listings l ON l.store_id=a.store_id AND l.site_id=a.site_id AND l.logistic_type=a.logistic_type
  AND l.listing_id=i.verified_listing->>'ItemID'
  AND l.details->>'id'=l.listing_id AND l.details->>'site_id'=a.site_id AND l.details->>'seller_id'=a.site_seller_id
  AND l.details->>'user_product_id'=i.verified_listing->>'SiteUPID'
  AND COALESCE(l.details->>'user_logistic_type',a.logistic_type)=a.logistic_type
  AND l.details->'partial'='false'::jsonb AND l.detail_unavailable_at IS NULL
  AND (l.details->'variations' IS NULL OR l.details->'variations'='null'::jsonb OR l.details->'variations'='[]'::jsonb)
 LEFT JOIN app.meli_item_notifications notice ON notice.store_id=a.store_id AND notice.owner_user_id=a.owner_user_id
  AND notice.parent_seller_id=a.parent_seller_id AND notice.site_id=a.site_id AND notice.seller_id=a.site_seller_id AND notice.item_id=l.listing_id
 WHERE a.owner_user_id=$1::uuid AND a.request_id IN (SELECT value::uuid FROM unnest($2::text[]) AS ids(value)) AND a.state='success' AND a.released_at IS NULL
 AND c.status='connected' AND c.marketplaces_status='verified' AND c.seller_id=a.parent_seller_id
 AND (SELECT count(*) FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'site_id'=a.site_id AND m->>'logistic_type'=a.logistic_type)=1
 AND EXISTS(SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'site_id'=a.site_id AND m->>'logistic_type'=a.logistic_type AND m->>'user_id'=a.site_seller_id)
 ORDER BY a.request_id,i.variant_key`
