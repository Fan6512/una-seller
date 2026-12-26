package meli

import (
	"context"
	"encoding/json"
	"math/big"
	"sort"
	"strings"
	"time"
)

// Dashboard amounts are USD, based on local observations, never platform
// coverage or settlement evidence. Independent metric coverage is explicit.
type OperationsDashboardMetrics struct {
	OrderCount            *int    `json:"order_count"`
	SalesUSD              *string `json:"sales_usd"`
	SalesOrders           int     `json:"sales_orders"`
	ReviewOrders          int     `json:"review_orders"`
	Quantity              *int64  `json:"quantity"`
	QuantityOrders        int     `json:"quantity_orders"`
	ExpectedProfitUSD     *string `json:"expected_profit_usd"`
	ProfitOrders          int     `json:"profit_orders"`
	ManualExpectedOrders  int     `json:"manual_expected_orders"`
	BillingExpectedOrders int     `json:"billing_expected_orders"`
	ProfitMarginPercent   *string `json:"profit_margin_percent"`
	MarginOrders          int     `json:"margin_orders"`
	MarginSalesUSD        *string `json:"margin_sales_usd"`
	SettlementProfitUSD   *string `json:"settlement_profit_usd"`
	SettlementAvailable   bool    `json:"settlement_available"`
	RefundedOrders        int     `json:"refunded_orders"`
	CancelledOrders       int     `json:"cancelled_orders"`
	OtherOrders           int     `json:"other_orders"`
}

type OperationsDashboardDay struct {
	Day               string  `json:"day"`
	SalesUSD          *string `json:"sales_usd"`
	ExpectedProfitUSD *string `json:"expected_profit_usd"`
	SalesOrders       int     `json:"sales_orders"`
	ProfitOrders      int     `json:"profit_orders"`
}

type OperationsDashboardRank struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	SalesUSD    *string `json:"sales_usd"`
	OrderCount  int     `json:"order_count"`
	SalesOrders int     `json:"sales_orders"`
}

type OperationsDashboardProduct struct {
	ID                string  `json:"id"`
	Label             string  `json:"label"`
	ProductID         string  `json:"product_id"`
	StoreID           string  `json:"store_id"`
	Site              string  `json:"site"`
	SellerID          string  `json:"seller_id"`
	LogisticType      string  `json:"logistic_type"`
	Quantity          *int64  `json:"quantity"`
	SalesUSD          *string `json:"sales_usd"`
	ExpectedProfitUSD *string `json:"expected_profit_usd"`
	ProfitOrders      int     `json:"profit_orders"`
}

type OperationsDashboardWork struct {
	Truncated bool `json:"truncated"`

	Unpurchased        *int `json:"unpurchased"`
	AwaitingDispatch   *int `json:"awaiting_dispatch"`
	OverdueDispatch    *int `json:"overdue_dispatch"`
	LogisticsException *int `json:"logistics_exception"`
}

type OperationsDashboard struct {
	OperationsSummary
	ScopeAvailable          bool                         `json:"scope_available"`
	Days                    int                          `json:"days"`
	FromDay                 string                       `json:"from_day"`
	ToDay                   string                       `json:"to_day"`
	LastOrderSyncAt         *time.Time                   `json:"last_order_sync_at"`
	Metrics                 OperationsDashboardMetrics   `json:"metrics"`
	Trend                   []OperationsDashboardDay     `json:"trend"`
	StoreRanking            []OperationsDashboardRank    `json:"store_ranking"`
	SiteRanking             []OperationsDashboardRank    `json:"site_ranking"`
	ProductSales            []OperationsDashboardProduct `json:"product_sales"`
	ProductProfit           []OperationsDashboardProduct `json:"product_profit"`
	ProductRankingTruncated bool                         `json:"product_ranking_truncated"`
	Messages                OperationsMessages           `json:"messages"`
	Work                    OperationsDashboardWork      `json:"work"`
}

func ValidOperationsDashboardDays(days int) bool {
	return days == 1 || days == 7 || days == 30 || days == 90
}

// Recheck the complete selected set rather than summing arbitrary subsets if
// authorization mappings collide. Each financial/order scan employs the same
// current owner/store/site/logistic/child identity independently.
const dashboardMarketsSQL = `WITH all_markets AS (
	SELECT DISTINCT c.id,c.owner_user_id,c.seller_id AS parent_id,
	  m.value->>'site_id' AS site,m.value->>'user_id' AS child,m.value->>'logistic_type' AS logistic
	FROM app.meli_store_connections c CROSS JOIN LATERAL jsonb_array_elements(c.marketplaces) m(value)
	WHERE c.owner_user_id=$1::uuid AND c.status='connected' AND c.marketplaces_status='verified'
	  AND m.value->>'site_id' IS DISTINCT FROM 'CBT'
), markets AS (
	SELECT * FROM all_markets WHERE ($2='' OR id::text=$2) AND ($3='' OR site=$3)
), valid_scope AS (
	SELECT EXISTS (SELECT 1 FROM markets)
	  AND NOT EXISTS (SELECT 1 FROM markets WHERE child IS NULL OR child !~ '^[1-9][0-9]{0,29}$'
	    OR site IS NULL OR site !~ '^[A-Z]{3,8}$' OR logistic IS NULL OR logistic !~ '^[a-z_]{1,40}$')
	  AND NOT EXISTS (SELECT 1 FROM markets GROUP BY id,site,logistic HAVING count(DISTINCT child)<>1)
	  AND NOT EXISTS (SELECT 1 FROM all_markets a JOIN markets m ON a.owner_user_id=m.owner_user_id AND a.child=m.child
	    WHERE a.id<>m.id OR a.parent_id<>m.parent_id OR a.site IS DISTINCT FROM m.site)
	  AS ok
)`

const dashboardProductLimit = 20000

const dashboardOrderScopeSQL = `c.owner_user_id=$1::uuid AND c.status='connected' AND c.marketplaces_status='verified'
	AND EXISTS (SELECT 1 FROM markets m WHERE m.id=o.store_id AND m.owner_user_id=c.owner_user_id
	  AND m.parent_id=c.seller_id AND m.site=o.site_id AND m.child=o.seller_id AND m.logistic=o.logistic_type)
	AND (SELECT ok FROM valid_scope)`

// The current work counters are not date-filtered. Use the actual order page
// business/fulfillment status and official SLA cutoff, never inferred urgency.
func (s *Service) dashboardWork(ctx context.Context, owner, store, site string) (OperationsDashboardWork, *time.Time, bool, error) {
	var out OperationsDashboardWork
	var last *time.Time
	var valid bool
	var observed, procurement, dispatch, overdue, exceptions, unknownFulfillment, unknownDeadline int
	err := s.db.QueryRow(ctx, dashboardMarketsSQL+`, work AS (
	  SELECT (`+orderBusinessStatusSQL+`) AS business,(`+orderFulfillmentStatusSQL+`) AS fulfillment,
	    o.updated_at,sla.expected_date
	  FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
	  LEFT JOIN app.meli_order_purchases p ON
	    (p.store_id,p.site_id,p.logistic_type,p.seller_id,p.order_id)=(o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)
	  LEFT JOIN app.meli_order_dispatch_sla sla ON
	    (sla.store_id,sla.site_id,sla.logistic_type,sla.seller_id,sla.order_id,sla.shipment_id)=(o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id,o.shipment_id)
	  WHERE `+dashboardOrderScopeSQL+`
	  LIMIT $4
	)
	SELECT (SELECT ok FROM valid_scope), count(*),max(updated_at),
	  count(*) FILTER (WHERE business='unpurchased'),
	  count(*) FILTER (WHERE fulfillment='awaiting_dispatch' OR (fulfillment='label_printed' AND expected_date<=now())),
	  count(*) FILTER (WHERE fulfillment IN ('awaiting_dispatch','label_printed') AND expected_date<=now()),
	  count(*) FILTER (WHERE fulfillment IN ('logistics_exception','shipment_cancelled')),
	  count(*) FILTER (WHERE fulfillment='paid'),
	  count(*) FILTER (WHERE fulfillment='paid' OR (fulfillment IN ('awaiting_dispatch','label_printed') AND expected_date IS NULL))
	FROM work`, owner, store, site, operationsSalesLimit+1).Scan(&valid, &observed, &last, &procurement, &dispatch, &overdue, &exceptions, &unknownFulfillment, &unknownDeadline)
	if err != nil {
		return out, nil, false, err
	}
	if observed > operationsSalesLimit {
		out.Truncated = true
		return out, nil, valid, nil
	}
	if valid && observed > 0 {
		out.Unpurchased = &procurement
		if dispatch > 0 || unknownDeadline == 0 {
			out.AwaitingDispatch = &dispatch
		}
		if overdue > 0 || unknownDeadline == 0 {
			out.OverdueDispatch = &overdue
		}
		if exceptions > 0 || unknownFulfillment == 0 {
			out.LogisticsException = &exceptions
		}
	}
	return out, last, valid, nil
}

type dashboardTotals struct {
	paid, salesOrders, profitOrders, quantityOrders int
	manual, billing, refunded, cancelled, other     int
	marginOrders                                    int
	quantity                                        int64
	sales, profit, marginSales, marginProfit        big.Rat
}

func dashboardAmount(value *big.Rat, count int) *string {
	if count == 0 {
		return nil
	}
	amount := fixedPoint(roundRatio(value, 100), 2)
	return &amount
}

// Quantity evidence is independent of currency and requires complete usable
// item identity and unambiguous lines within the stored official order.
func dashboardQuantity(lines []OrderLine) (int64, bool) {
	if len(lines) == 0 || len(lines) > 100 || orderItemsNeedReview(lines) {
		return 0, false
	}
	var quantity int64
	elements := make(map[string]bool, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line.ItemID) == "" || len(line.ItemID) > 100 || line.Quantity < 1 || line.Quantity > 100000 {
			return 0, false
		}
		if line.ElementID != "" {
			if elements[line.ElementID] {
				return 0, false
			}
			elements[line.ElementID] = true
		}
		quantity += int64(line.Quantity)
	}
	return quantity, true
}

// Dashboard sales require the same complete identity/quantity evidence as
// dashboard quantity, then reuse the existing explicit USD amount contract.
// A malformed/duplicate line is not zero and is not partially accepted.
func dashboardOrderAmounts(lines []OrderLine) (*big.Rat, int64, bool) {
	quantity, ok := dashboardQuantity(lines)
	if !ok {
		return nil, 0, false
	}
	sales, _ := new(big.Rat).SetString(orderSalesAmountUSD(lines))
	return sales, quantity, true
}

func (t *dashboardTotals) addPaid(sales, profit *big.Rat, source string, quantity int64, quantityOK bool) {
	t.paid++
	if sales != nil {
		t.salesOrders++
		t.sales.Add(&t.sales, sales)
	}
	if quantityOK {
		t.quantityOrders++
		t.quantity += quantity
	}
	if profit != nil {
		t.profitOrders++
		t.profit.Add(&t.profit, profit)
		switch source {
		case ExpectedNetSellerCenter:
			t.manual++
		case ExpectedNetBillingEstimate:
			t.billing++
		}
		if sales != nil {
			t.marginOrders++
			t.marginSales.Add(&t.marginSales, sales)
			t.marginProfit.Add(&t.marginProfit, profit)
		}
	}
}

func (t *dashboardTotals) metrics() OperationsDashboardMetrics {
	out := OperationsDashboardMetrics{
		SalesUSD: dashboardAmount(&t.sales, t.salesOrders), SalesOrders: t.salesOrders, ReviewOrders: t.paid - t.salesOrders,
		QuantityOrders: t.quantityOrders, ExpectedProfitUSD: dashboardAmount(&t.profit, t.profitOrders), ProfitOrders: t.profitOrders,
		ManualExpectedOrders: t.manual, BillingExpectedOrders: t.billing, MarginOrders: t.marginOrders,
		MarginSalesUSD: dashboardAmount(&t.marginSales, t.marginOrders),
		RefundedOrders: t.refunded, CancelledOrders: t.cancelled, OtherOrders: t.other,
	}
	if t.paid+t.refunded+t.cancelled+t.other > 0 {
		out.OrderCount = &t.paid
	}
	if t.quantityOrders > 0 {
		out.Quantity = &t.quantity
	}
	if t.marginOrders > 0 && t.marginSales.Sign() > 0 {
		percent := new(big.Rat).Mul(new(big.Rat).Quo(&t.marginProfit, &t.marginSales), big.NewRat(100, 1))
		value := fixedPoint(roundRatio(percent, 100), 2)
		out.ProfitMarginPercent = &value
	}
	// The historical manual order-profit confirmation isn't proof of funds
	// settlement (FIN-02B ledger and receivable matching remain unimplemented).
	return out
}

type dashboardRankTotal struct {
	label string
	dashboardTotals
}

type dashboardProductTotal struct {
	item          OperationsDashboardProduct
	sales, profit big.Rat
	salesOrders   int
	profitOrders  int
	quantity      int64
}

func dashboardRankBucket(buckets map[string]*dashboardRankTotal, id, label string) *dashboardRankTotal {
	if buckets[id] == nil {
		buckets[id] = &dashboardRankTotal{label: label}
	}
	return buckets[id]
}

func dashboardRanks(buckets map[string]*dashboardRankTotal) []OperationsDashboardRank {
	out := make([]OperationsDashboardRank, 0, len(buckets))
	for id, bucket := range buckets {
		out = append(out, OperationsDashboardRank{
			ID: id, Label: bucket.label, SalesUSD: dashboardAmount(&bucket.sales, bucket.salesOrders),
			OrderCount: bucket.paid, SalesOrders: bucket.salesOrders,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := buckets[out[i].ID], buckets[out[j].ID]
		if (a.salesOrders != 0) != (b.salesOrders != 0) {
			return a.salesOrders != 0
		}
		if cmp := a.sales.Cmp(&b.sales); cmp != 0 {
			return cmp > 0
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func dashboardProductBucket(buckets map[string]*dashboardProductTotal, store, site, logistic, seller string, line OrderLine) *dashboardProductTotal {
	// JSON array is an unambiguous identity even if an opaque item ID contains
	// a delimiter. No merging of similarly titled or cross-account products.
	identity, _ := json.Marshal([]string{store, site, logistic, seller, line.ItemID})
	key := string(identity)
	title := strings.TrimSpace(line.Title)
	if len(title) > 1000 {
		title = ""
	}
	if buckets[key] == nil {
		buckets[key] = &dashboardProductTotal{item: OperationsDashboardProduct{
			ID: key, Label: title, ProductID: line.ItemID, StoreID: store, Site: site,
			LogisticType: logistic, SellerID: seller,
		}}
	}
	item := buckets[key]
	if item.item.Label == "" {
		item.item.Label = title
	}
	return item
}

func dashboardProducts(buckets map[string]*dashboardProductTotal) ([]OperationsDashboardProduct, []OperationsDashboardProduct) {
	sales := make([]OperationsDashboardProduct, 0, len(buckets))
	profit := make([]OperationsDashboardProduct, 0, len(buckets))
	for _, b := range buckets {
		item := b.item
		if item.Label == "" {
			item.Label = item.ProductID
		}
		item.SalesUSD = dashboardAmount(&b.sales, b.salesOrders)
		if b.salesOrders > 0 {
			item.Quantity = &b.quantity
		}
		item.ExpectedProfitUSD = dashboardAmount(&b.profit, b.profitOrders)
		item.ProfitOrders = b.profitOrders
		if b.salesOrders > 0 {
			sales = append(sales, item)
		}
		if b.profitOrders > 0 {
			profit = append(profit, item)
		}
	}
	sort.Slice(sales, func(i, j int) bool {
		a, b := sales[i], sales[j]
		if *a.Quantity != *b.Quantity {
			return *a.Quantity > *b.Quantity
		}
		if cmp := buckets[a.ID].sales.Cmp(&buckets[b.ID].sales); cmp != 0 {
			return cmp > 0
		}
		return a.ID < b.ID
	})
	sort.Slice(profit, func(i, j int) bool {
		a, b := profit[i], profit[j]
		if cmp := buckets[a.ID].profit.Cmp(&buckets[b.ID].profit); cmp != 0 {
			return cmp > 0
		}
		return a.ID < b.ID
	})
	if len(sales) > 10 {
		sales = sales[:10]
	}
	if len(profit) > 10 {
		profit = profit[:10]
	}
	return sales, profit
}

func (s *Service) OperationsDashboard(ctx context.Context, owner, store, site string, days int) (OperationsDashboard, error) {
	out := OperationsDashboard{
		Days: days, Trend: []OperationsDashboardDay{}, StoreRanking: []OperationsDashboardRank{},
		SiteRanking: []OperationsDashboardRank{}, ProductSales: []OperationsDashboardProduct{}, ProductProfit: []OperationsDashboardProduct{},
	}
	if !validUUID(owner) || !ValidOperationsFilter(store, site) || !ValidOperationsDashboardDays(days) {
		return out, ErrOrderInvalidResponse
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	summary, err := s.OperationsSummary(ctx, owner)
	if err != nil {
		return out, err
	}
	out.OperationsSummary = summary
	out.ToDay, _, _ = salesDay(summary.CheckedAt)
	_, today, tomorrow := salesDay(summary.CheckedAt)
	from := today.AddDate(0, 0, 1-days)
	out.FromDay, _, _ = salesDay(from)
	if !salesScopeAvailable(summary, store, site) {
		return out, nil
	}
	out.Work, out.LastOrderSyncAt, out.ScopeAvailable, err = s.dashboardWork(ctx, owner, store, site)
	if err != nil || !out.ScopeAvailable {
		return out, err
	}
	out.Messages, err = s.operationsMessages(ctx, owner, store, site, summary)
	if err != nil {
		return out, err
	}

	// One bounded scan of local verified orders and existing profit inputs. No
	// new provider reads or per-order SQL requests, no client-side order export.
	rows, err := s.db.Query(ctx, dashboardMarketsSQL+`
	SELECT (SELECT ok FROM valid_scope),o.store_id::text,o.site_id,o.logistic_type,o.seller_id,o.status,o.order_items,`+expectedProfitFields+`
	FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
	`+expectedProfitJoins+`
	WHERE `+dashboardOrderScopeSQL+` AND o.date_created >= $4 AND o.date_created < $5
	ORDER BY o.date_created DESC,o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id
	LIMIT $6`, owner, store, site, from, tomorrow, operationsSalesLimit+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var total dashboardTotals
	daily := make(map[string]*dashboardTotals, days)
	storeRanks, siteRanks := map[string]*dashboardRankTotal{}, map[string]*dashboardRankTotal{}
	products := map[string]*dashboardProductTotal{}
	labels := map[string]string{}
	for _, st := range summary.Stores {
		labels[st.StoreID] = st.Nickname
	}
	count := 0
	for rows.Next() {
		count++
		if count > operationsSalesLimit {
			// Do not present totals or ranks from an arbitrary first 10k.
			out.Truncated = true
			return out, nil
		}
		var scopeOK bool
		var storeID, siteID, logistic, seller, status string
		var raw []byte
		var input expectedProfitInput
		if err := rows.Scan(append([]any{&scopeOK, &storeID, &siteID, &logistic, &seller, &status, &raw}, input.scanArgs()...)...); err != nil {
			return out, err
		}
		if !scopeOK {
			return OperationsDashboard{}, ErrOrderInvalidResponse
		}
		switch status {
		case "paid":
		case "refunded", "partially_refunded":
			total.refunded++
			continue
		case "cancelled":
			total.cancelled++
			continue
		default:
			total.other++
			continue
		}
		day, _, _ := salesDay(input.created)
		if daily[day] == nil {
			daily[day] = &dashboardTotals{}
		}
		var lines []OrderLine
		var sales, profit *big.Rat
		var quantity int64
		var quantityOK bool
		if json.Unmarshal(raw, &lines) == nil {
			sales, quantity, quantityOK = dashboardOrderAmounts(lines)
		}
		result := input.result()
		source := ""
		if result.Profit != nil {
			source = result.Profit.NetSource
			if source == ExpectedNetSellerCenter || source == ExpectedNetBillingEstimate {
				profit, _ = new(big.Rat).SetString(result.Profit.ProfitUSD)
			}
		}
		total.addPaid(sales, profit, source, quantity, quantityOK)
		daily[day].addPaid(sales, profit, source, quantity, quantityOK)
		dashboardRankBucket(storeRanks, storeID, labels[storeID]).addPaid(sales, nil, "", 0, false)
		dashboardRankBucket(siteRanks, siteID, siteID).addPaid(sales, nil, "", 0, false)
		if !out.ProductRankingTruncated && quantityOK && sales != nil {
			for _, line := range lines {
				item := dashboardProductBucket(products, storeID, siteID, logistic, seller, line)
				price, _ := new(big.Rat).SetString(line.UnitPrice)
				item.sales.Add(&item.sales, price.Mul(price, big.NewRat(int64(line.Quantity), 1)))
				item.salesOrders++
				item.quantity += int64(line.Quantity)
			}
		}
		// Never allocate order-level costs/profit across multiple items. Only
		// one unambiguous commercial line proves a product-level attribution.
		if !out.ProductRankingTruncated && quantityOK && len(lines) == 1 && profit != nil {
			item := dashboardProductBucket(products, storeID, siteID, logistic, seller, lines[0])
			item.profit.Add(&item.profit, profit)
			item.profitOrders++
		}
		if len(products) > dashboardProductLimit {
			products = nil
			out.ProductRankingTruncated = true
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Metrics = total.metrics()
	for i := 0; i < days; i++ {
		day, _, _ := salesDay(from.AddDate(0, 0, i))
		point := OperationsDashboardDay{Day: day}
		if t := daily[day]; t != nil {
			point.SalesUSD, point.ExpectedProfitUSD = dashboardAmount(&t.sales, t.salesOrders), dashboardAmount(&t.profit, t.profitOrders)
			point.SalesOrders, point.ProfitOrders = t.salesOrders, t.profitOrders
		}
		out.Trend = append(out.Trend, point)
	}
	out.StoreRanking, out.SiteRanking = dashboardRanks(storeRanks), dashboardRanks(siteRanks)
	out.ProductSales, out.ProductProfit = dashboardProducts(products)
	return out, nil
}
