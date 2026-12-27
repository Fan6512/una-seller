package meli

import (
	"context"
	"encoding/json"
	"math/big"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// An order-date report of local observations. Source-separated expected net
// and profit are intentionally not a settlement ledger.
type FinanceReportSource struct {
	NetUSD       *string `json:"net_usd"`
	NetOrders    int     `json:"net_orders"`
	ProfitUSD    *string `json:"profit_usd"`
	ProfitCNY    *string `json:"profit_cny"`
	ProfitOrders int     `json:"profit_orders"`
}
type FinanceReportReason struct {
	Reason string `json:"reason"`
	Orders int    `json:"orders"`
}
type FinanceReportMetrics struct {
	ObservedOrders         int                   `json:"observed_orders"`
	PaidOrders             int                   `json:"paid_orders"`
	SalesUSD               *string               `json:"sales_usd"`
	SalesOrders            int                   `json:"sales_orders"`
	Manual                 FinanceReportSource   `json:"manual"`
	Billing                FinanceReportSource   `json:"billing"`
	BillingShipmentUnknown int                   `json:"billing_shipment_unknown"`
	ProfitMissing          []FinanceReportReason `json:"profit_missing"`
	RefundedOrders         int                   `json:"refunded_orders"`
	CancelledOrders        int                   `json:"cancelled_orders"`
	OtherOrders            int                   `json:"other_orders"`
	SettlementAvailable    bool                  `json:"settlement_available"`
	SettlementProfitUSD    *string               `json:"settlement_profit_usd"`
}
type FinanceReportRow struct {
	StoreID  string               `json:"store_id"`
	Site     string               `json:"site"`
	Logistic string               `json:"logistic_type"`
	Metrics  FinanceReportMetrics `json:"metrics"`
}
type FinanceReport struct {
	StoreID        string                `json:"store_id"`
	Site           string                `json:"site"`
	FromDay        string                `json:"from_day"`
	ToDay          string                `json:"to_day"`
	CheckedAt      time.Time             `json:"checked_at"`
	CacheOnly      bool                  `json:"cache_only"`
	ScopeAvailable bool                  `json:"scope_available"`
	Truncated      bool                  `json:"truncated"`
	Metrics        *FinanceReportMetrics `json:"metrics"`
	Rows           []FinanceReportRow    `json:"rows"`
}

const financeReportGroupLimit = 1000

func financeReportRange(from, to string, now time.Time) (time.Time, time.Time, bool) {
	zone := time.FixedZone("Beijing", 8*60*60)
	start, err := time.ParseInLocation("2006-01-02", from, zone)
	if err != nil || start.Year() < 1 || start.Format("2006-01-02") != from {
		return time.Time{}, time.Time{}, false
	}
	last, err := time.ParseInLocation("2006-01-02", to, zone)
	_, today, _ := salesDay(now)
	if err != nil || last.Format("2006-01-02") != to || start.After(last) ||
		last.Sub(start) >= 90*24*time.Hour || last.After(today) {
		return time.Time{}, time.Time{}, false
	}
	return start.UTC(), last.AddDate(0, 0, 1).UTC(), true
}

func ValidFinanceReportRange(from, to string, now time.Time) bool {
	_, _, ok := financeReportRange(from, to, now)
	return ok
}

type financeSourceTotals struct {
	net, usd, cny           big.Rat
	netOrders, profitOrders int
}

func (t *financeSourceTotals) metrics() FinanceReportSource {
	return FinanceReportSource{
		NetUSD: dashboardAmount(&t.net, t.netOrders), NetOrders: t.netOrders,
		ProfitUSD: dashboardAmount(&t.usd, t.profitOrders), ProfitCNY: dashboardAmount(&t.cny, t.profitOrders), ProfitOrders: t.profitOrders,
	}
}

type financeTotals struct {
	dashboardTotals
	manual, billing        financeSourceTotals
	missing                map[string]int
	billingShipmentUnknown int
}
type financeFact struct {
	status                           string
	sales, net, profitUSD, profitCNY *big.Rat
	source, reason                   string
	shipmentUnknown                  bool
}

func financeOrderFact(status string, raw []byte, input expectedProfitInput) financeFact {
	fact := financeFact{status: status}
	if status != "paid" {
		return fact
	}
	var lines []OrderLine
	if json.Unmarshal(raw, &lines) == nil {
		fact.sales, _, _ = dashboardOrderAmounts(lines)
	}
	result := input.result()
	fact.reason = result.Reason
	if result.NetSource != ExpectedNetSellerCenter && result.NetSource != ExpectedNetBillingEstimate {
		return fact
	}
	fact.source = result.NetSource
	if result.NetUSD != nil {
		fact.net, _ = new(big.Rat).SetString(*result.NetUSD)
	}
	fact.shipmentUnknown = result.NetRisk == BillingEstimateShipmentUnknown
	if result.Profit != nil && fact.net != nil && result.Profit.NetSource == fact.source {
		usd, okUSD := new(big.Rat).SetString(result.Profit.ProfitUSD)
		cny, okCNY := new(big.Rat).SetString(result.Profit.ProfitCNY)
		if okUSD && okCNY {
			fact.profitUSD, fact.profitCNY = usd, cny
		}
	}
	return fact
}
func financeMissingReason(reason string) string {
	switch reason {
	case "net_unconfirmed", "order_or_billing_unavailable", "confirmation_stale", "estimate_stale", "billing_review",
		"purchase_missing", "fx_missing", "packing_missing", "inputs_invalid":
		return reason
	default:
		return "inputs_invalid"
	}
}
func (t *financeTotals) add(f financeFact) {
	switch f.status {
	case "refunded", "partially_refunded":
		t.refunded++
		return
	case "cancelled":
		t.cancelled++
		return
	case "paid":
	default:
		t.other++
		return
	}
	t.addPaid(f.sales, f.profitUSD, f.source, 0, false)
	var source *financeSourceTotals
	switch f.source {
	case ExpectedNetSellerCenter:
		source = &t.manual
	case ExpectedNetBillingEstimate:
		source = &t.billing
	}
	if source != nil && f.net != nil {
		source.net.Add(&source.net, f.net)
		source.netOrders++
		if f.source == ExpectedNetBillingEstimate && f.shipmentUnknown {
			t.billingShipmentUnknown++
		}
		if f.profitUSD != nil && f.profitCNY != nil {
			source.usd.Add(&source.usd, f.profitUSD)
			source.cny.Add(&source.cny, f.profitCNY)
			source.profitOrders++
			return
		}
	}
	if t.missing == nil {
		t.missing = map[string]int{}
	}
	t.missing[financeMissingReason(f.reason)]++
}
func (t *financeTotals) reportMetrics() FinanceReportMetrics {
	m := t.metrics()
	out := FinanceReportMetrics{ObservedOrders: t.paid + t.refunded + t.cancelled + t.other, PaidOrders: t.paid, SalesUSD: m.SalesUSD, SalesOrders: t.salesOrders,
		Manual: t.manual.metrics(), Billing: t.billing.metrics(), BillingShipmentUnknown: t.billingShipmentUnknown,
		RefundedOrders: t.refunded, CancelledOrders: t.cancelled, OtherOrders: t.other, ProfitMissing: []FinanceReportReason{}}
	for code, count := range t.missing {
		out.ProfitMissing = append(out.ProfitMissing, FinanceReportReason{code, count})
	}
	sort.Slice(out.ProfitMissing, func(i, j int) bool { return out.ProfitMissing[i].Reason < out.ProfitMissing[j].Reason })
	return out
}

// Both the scope gate and the financial scan use one repeatable-read, read-only
// snapshot. No operation or token refresh is dispatched. Do not silently
// present totals for a subset of an invalid/over-limit multi-store selection.
func (s *Service) FinanceReport(ctx context.Context, owner, store, site, fromDay, toDay string) (FinanceReport, error) {
	now := time.Now().UTC()
	out := FinanceReport{StoreID: store, Site: site, FromDay: fromDay, ToDay: toDay, CheckedAt: now, CacheOnly: true, Rows: []FinanceReportRow{}}
	from, to, valid := financeReportRange(fromDay, toDay, now)
	if !validUUID(owner) || !ValidOperationsFilter(store, site) || !valid {
		return out, ErrOrderInvalidResponse
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		_ = tx.Rollback(cleanup)
	}()
	err = tx.QueryRow(ctx, dashboardMarketsSQL+`, selected_stores AS (
 SELECT id,status,marketplaces_status FROM app.meli_store_connections
 WHERE owner_user_id=$1::uuid AND unbound_at IS NULL AND ($2='' OR id::text=$2) ORDER BY id LIMIT 101
 )
 SELECT COALESCE((SELECT ok FROM valid_scope) AND EXISTS(SELECT 1 FROM selected_stores)
 AND (SELECT count(*) FROM selected_stores)<=100
 AND NOT EXISTS(SELECT 1 FROM selected_stores WHERE status IS DISTINCT FROM 'connected'
 OR marketplaces_status IS DISTINCT FROM 'verified')
 AND NOT EXISTS(SELECT 1 FROM selected_stores c WHERE NOT EXISTS(SELECT 1 FROM all_markets a WHERE a.id=c.id))
 AND (SELECT count(*) FROM markets)<=$4,false)`, owner, store, site, financeReportGroupLimit).Scan(&out.ScopeAvailable)
	if err != nil {
		return out, err
	}
	if !out.ScopeAvailable {
		return out, tx.Commit(ctx)
	}
	rows, err := tx.Query(ctx, dashboardMarketsSQL+`
 SELECT o.store_id::text,o.site_id,o.logistic_type,o.status,o.order_items,`+expectedProfitFields+`
 FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
 `+expectedProfitJoins+`
 WHERE `+dashboardOrderScopeSQL+` AND o.date_created >= $4 AND o.date_created < $5
 ORDER BY o.date_created DESC,o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id
 LIMIT $6`, owner, store, site, from, to, operationsSalesLimit+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	type key struct{ store, site, logistic string }
	var total financeTotals
	buckets := map[key]*financeTotals{}
	count := 0
	for rows.Next() {
		count++
		if count > operationsSalesLimit {
			out.Truncated = true
			rows.Close()
			return out, tx.Commit(ctx)
		}
		var k key
		var status string
		var raw []byte
		var input expectedProfitInput
		if err = rows.Scan(append([]any{&k.store, &k.site, &k.logistic, &status, &raw}, input.scanArgs()...)...); err != nil {
			return out, err
		}
		bucket := buckets[k]
		if bucket == nil {
			if len(buckets) >= financeReportGroupLimit {
				out.Truncated = true
				rows.Close()
				return out, tx.Commit(ctx)
			}
			bucket = &financeTotals{}
			buckets[k] = bucket
		}
		fact := financeOrderFact(status, raw, input)
		total.add(fact)
		bucket.add(fact)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	if err = tx.Commit(ctx); err != nil {
		return out, err
	}
	metrics := total.reportMetrics()
	out.Metrics = &metrics
	for k, b := range buckets {
		out.Rows = append(out.Rows, FinanceReportRow{StoreID: k.store, Site: k.site, Logistic: k.logistic, Metrics: b.reportMetrics()})
	}
	sort.Slice(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if a.StoreID != b.StoreID {
			return a.StoreID < b.StoreID
		}
		if a.Site != b.Site {
			return a.Site < b.Site
		}
		return a.Logistic < b.Logistic
	})
	return out, nil
}
