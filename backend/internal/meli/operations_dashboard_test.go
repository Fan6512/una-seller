package meli

import (
	"context"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDashboardMetricCoverageAndScopedProductRanking(t *testing.T) {
	var total dashboardTotals
	unknown := total.metrics()
	if unknown.OrderCount != nil || unknown.Quantity != nil || unknown.SalesUSD != nil || unknown.ExpectedProfitUSD != nil ||
		unknown.SettlementProfitUSD != nil || unknown.SettlementAvailable || unknown.ProfitMarginPercent != nil {
		t.Fatalf("missing data is not zero: %+v", unknown)
	}
	total.addPaid(big.NewRat(100, 1), big.NewRat(20, 1), ExpectedNetSellerCenter, 2, true)
	total.addPaid(big.NewRat(50, 1), nil, "", 1, true)
	total.addPaid(nil, big.NewRat(-5, 1), ExpectedNetBillingEstimate, 0, false)
	total.addPaid(big.NewRat(0, 1), big.NewRat(0, 1), ExpectedNetBillingEstimate, 1, true)
	m := total.metrics()
	if m.OrderCount == nil || *m.OrderCount != 4 || m.SalesUSD == nil || *m.SalesUSD != "150.00" || m.SalesOrders != 3 ||
		m.ExpectedProfitUSD == nil || *m.ExpectedProfitUSD != "15.00" || m.ProfitOrders != 3 || m.ManualExpectedOrders != 1 ||
		m.BillingExpectedOrders != 2 || m.MarginOrders != 2 || m.MarginSalesUSD == nil || *m.MarginSalesUSD != "100.00" ||
		m.ProfitMarginPercent == nil || *m.ProfitMarginPercent != "20.00" || m.Quantity == nil || *m.Quantity != 4 ||
		m.QuantityOrders != 3 || m.ReviewOrders != 1 || m.SettlementProfitUSD != nil || m.SettlementAvailable {
		t.Fatalf("coverage or comparable-order denominator wrong: %+v", m)
	}
	var zero dashboardTotals
	zero.addPaid(big.NewRat(0, 1), big.NewRat(0, 1), ExpectedNetSellerCenter, 1, true)
	z := zero.metrics()
	if z.SalesUSD == nil || *z.SalesUSD != "0.00" || z.ExpectedProfitUSD == nil || *z.ExpectedProfitUSD != "0.00" ||
		z.ProfitMarginPercent != nil {
		t.Fatalf("verified zero or zero denominator wrong: %+v", z)
	}
	line := OrderLine{ItemID: "MLB1", Title: "same title", Quantity: 2, CurrencyID: "BRL"}
	if q, ok := dashboardQuantity([]OrderLine{line}); !ok || q != 2 {
		t.Fatal("quantity should not depend on currency")
	}
	if _, ok := dashboardQuantity([]OrderLine{line, line}); ok {
		t.Fatal("ambiguous duplicate order lines were counted")
	}
	valid := OrderLine{ItemID: "MLB1", ElementID: "element-a", Quantity: 2, UnitPrice: "3.25", CurrencyID: "USD"}
	other := valid
	other.ElementID = "element-b"
	amount, quantity, ok := dashboardOrderAmounts([]OrderLine{valid, other})
	if !ok || quantity != 4 || amount == nil || amount.Cmp(big.NewRat(13, 1)) != 0 {
		t.Fatal("distinct official elements for the same SKU must remain valid")
	}
	for _, invalid := range [][]OrderLine{
		{valid, valid},
		{{ElementID: "element-a", Quantity: 2, UnitPrice: "3.25", CurrencyID: "USD"}},
		{{ItemID: "MLB1", ElementID: "element-a", Quantity: 100001, UnitPrice: "3.25", CurrencyID: "USD"}},
	} {
		if amount, quantity, ok := dashboardOrderAmounts(invalid); ok || amount != nil || quantity != 0 {
			t.Fatal("invalid line identity produced a numeric sale or quantity")
		}
	}
	buckets := map[string]*dashboardProductTotal{}
	a := dashboardProductBucket(buckets, "store-a", "MLB", "remote", "111", line)
	b := dashboardProductBucket(buckets, "store-b", "MLB", "remote", "111", line)
	if a == b || a.item.ID == b.item.ID {
		t.Fatal("cross-store products merged")
	}
	a.salesOrders, a.quantity = 1, 2
	a.sales.SetInt64(10)
	b.salesOrders, b.quantity = 1, 10
	b.sales.SetInt64(1)
	a.profitOrders = 1
	a.profit.SetInt64(-5)
	sales, profits := dashboardProducts(buckets)
	if len(sales) != 2 || sales[0].StoreID != "store-b" || len(profits) != 1 || profits[0].ExpectedProfitUSD == nil ||
		*profits[0].ExpectedProfitUSD != "-5.00" {
		t.Fatalf("quantity/profit rankings wrong: %+v %+v", sales, profits)
	}
}

func TestOperationsDashboardOwnerRangeAndProfitPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PostgreSQL integration requires TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var owner, outsider, store, foreignStore, secondStore string
	for _, target := range []*string{&owner, &outsider, &store, &foreignStore, &secondStore} {
		if err := db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO app.users(id) VALUES($1),($2)`, owner, outsider)
	defer db.Exec(context.Background(), `DELETE FROM app.users WHERE id IN ($1,$2)`, owner, outsider)
	defer db.Exec(context.Background(), `DELETE FROM app.meli_store_connections WHERE id IN ($1,$2,$3)`, store, foreignStore, secondStore)
	for _, row := range [][3]string{{store, owner, "900"}, {foreignStore, outsider, "901"}} {
		exec(`INSERT INTO app.meli_store_connections
		 (id,owner_user_id,seller_id,nickname,marketplaces,marketplaces_status,status,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at)
		 VALUES($1,$2,$3,'dashboard-fixture','[{"user_id":"111","site_id":"MLB","logistic_type":"remote"}]','verified','connected',decode('aa','hex'),decode('aa','hex'),now()+interval '1 hour')`, row[0], row[1], row[2])
	}
	_, today, _ := salesDay(time.Now())
	d1 := today.AddDate(0, 0, -2)
	d2 := today.AddDate(0, 0, -8)
	exec(`INSERT INTO app.meli_orders
	 (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,order_items)
	 VALUES
	  ($1,'MLB','remote','111','901','paid','USD',99999,$2,now(),'[{"item_id":"MLB1","title":"one","quantity":2,"unit_price":"3.25","currency_id":"USD"}]'),
	  ($1,'MLB','remote','111','902','paid','USD',99,$2,now(),'[{"item_id":"MLB2","quantity":1,"unit_price":"50","currency_id":"BRL"}]'),
	  ($1,'MLB','remote','111','903','refunded','USD',100,$2,now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"100","currency_id":"USD"}]'),
	  ($1,'MLB','remote','111','904','cancelled','USD',100,$2,now(),'[]'),
	  ($1,'MLB','remote','111','905','payment_required','USD',100,$2,now(),'[]'),
	  ($1,'MLB','remote','111','906','paid','USD',10,$3,now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"10","currency_id":"USD"}]'),
	  ($1,'MLB','remote','222','907','paid','USD',1000,$2,now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"1000","currency_id":"USD"}]'),
	  ($4,'MLB','remote','111','901','paid','USD',1000,$2,now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"1000","currency_id":"USD"}]')`, store, d1, d2, foreignStore)
	exec(`UPDATE app.meli_orders SET billing_snapshot=jsonb_build_object('shipment_id','','preview',jsonb_build_object('order_id','901','available',true,'checked_at',now()))
	 WHERE store_id=$1 AND order_id='901' AND seller_id='111'`, store)
	exec(`INSERT INTO app.meli_order_purchases
	 (store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny)
	 VALUES($1,'MLB','remote','111','901','12345678',30)`, store)
	day, _, _ := salesDay(d1)
	previous, _, _ := salesDay(d1.AddDate(0, 0, -1))
	rate, err := db.Exec(ctx, `INSERT INTO app.daily_usd_cny_rates
	 (accounting_day,observation_day,raw_rate,locked_rate,source)
	 VALUES($1::date,$2::date,6.68,6.6,'frankfurter_v2_ecb') ON CONFLICT DO NOTHING`, day, previous)
	if err != nil {
		t.Fatal(err)
	}
	if rate.RowsAffected() == 1 {
		defer db.Exec(context.Background(), `DELETE FROM app.daily_usd_cny_rates WHERE accounting_day=$1::date`, day)
	}
	// This read-only dashboard must never need a provider transport.
	svc := &Service{db: db, cfg: Config{ClientID: "dashboard-test"}}
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	input, err := svc.GetExpectedOrderProfit(ctx, owner, store, scope, "901")
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := svc.ConfirmExpectedOrderProfit(ctx, owner, store, scope, "901", input.Revision, "7.90", "2", false)
	if err != nil || confirmed.Profit == nil {
		t.Fatalf("confirmed synthetic FIN-02A: %+v %v", confirmed, err)
	}
	// The order margin uses net proceeds, not the dashboard's sales denominator.
	checkMargins := func(items []OrderRecord) {
		t.Helper()
		found := 0
		for _, item := range items {
			if item.ID != "901" {
				if item.ExpectedMarginPercent != nil {
					t.Fatalf("unverified order %s received a margin", item.ID)
				}
				continue
			}
			found++
			if item.ExpectedMarginPercent == nil || confirmed.Profit.MarginPercent == nil ||
				*item.ExpectedMarginPercent != *confirmed.Profit.MarginPercent {
				t.Fatal("order list margin differs from FIN-02A")
			}
		}
		if found != 1 {
			t.Fatalf("expected exactly one owned order 901, got %d", found)
		}
	}
	list, err := svc.ListOrders(ctx, owner, store, scope, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	checkMargins(list.Items)
	search, err := svc.SearchOrders(ctx, owner, OrderSearchFilter{Store: "all", Site: "*", Logistic: "*"})
	if err != nil {
		t.Fatal(err)
	}
	var records []OrderRecord
	for _, row := range search.Items {
		records = append(records, row.OrderRecord)
	}
	checkMargins(records)
	got, err := svc.OperationsDashboard(ctx, owner, store, "MLB", 7)
	if err != nil {
		t.Fatal(err)
	}
	m := got.Metrics
	if !got.ScopeAvailable || got.Truncated || len(got.Trend) != 7 || m.OrderCount == nil || *m.OrderCount != 2 ||
		m.SalesUSD == nil || *m.SalesUSD != "6.50" || m.SalesOrders != 1 || m.ReviewOrders != 1 ||
		m.Quantity == nil || *m.Quantity != 3 || m.QuantityOrders != 2 ||
		m.ExpectedProfitUSD == nil || *m.ExpectedProfitUSD != confirmed.Profit.ProfitUSD || m.ManualExpectedOrders != 1 ||
		m.BillingExpectedOrders != 0 || m.SettlementAvailable || m.SettlementProfitUSD != nil ||
		m.RefundedOrders != 1 || m.CancelledOrders != 1 || m.OtherOrders != 1 || m.MarginOrders != 1 ||
		len(got.StoreRanking) != 1 || got.StoreRanking[0].ID != store || len(got.SiteRanking) != 1 ||
		len(got.ProductSales) != 1 || len(got.ProductProfit) != 1 || got.ProductProfit[0].ProductID != "MLB1" ||
		got.Work.Unpurchased == nil || *got.Work.Unpurchased != 2 || got.LastOrderSyncAt == nil {
		t.Fatalf("local scope/date/evidence wrong: %+v", got)
	}
	ninety, err := svc.OperationsDashboard(ctx, owner, "", "", 90)
	if err != nil || ninety.Metrics.SalesUSD == nil || *ninety.Metrics.SalesUSD != "16.50" ||
		ninety.Metrics.OrderCount == nil || *ninety.Metrics.OrderCount != 3 || len(ninety.Trend) != 90 {
		t.Fatalf("90-day scoped aggregation: %+v %v", ninety, err)
	}
	foreign, err := svc.OperationsDashboard(ctx, outsider, store, "MLB", 90)
	if err != nil || foreign.ScopeAvailable || foreign.Metrics.OrderCount != nil || len(foreign.StoreRanking) != 0 || foreign.LastOrderSyncAt != nil {
		t.Fatalf("foreign caller received data: %+v %v", foreign, err)
	}
	// Malformed financial line evidence excludes the entire sale. Valid
	// different element IDs on the same SKU remain a legitimate order.
	exec(`INSERT INTO app.meli_orders
	 (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,order_items)
	 VALUES
	  ($1,'MLB','remote','111','908','paid','USD',20,$2,now(),'[{"element_id":"dup","item_id":"MLB3","quantity":1,"unit_price":"10","currency_id":"USD"},{"element_id":"dup","item_id":"MLB3","quantity":1,"unit_price":"10","currency_id":"USD"}]'),
	  ($1,'MLB','remote','111','909','paid','USD',30,$2,now(),'[{"element_id":"empty","item_id":"","quantity":1,"unit_price":"30","currency_id":"USD"}]'),
	  ($1,'MLB','remote','111','910','paid','USD',4,$2,now(),'[{"element_id":"a","item_id":"MLB4","quantity":1,"unit_price":"2","currency_id":"USD"},{"element_id":"b","item_id":"MLB4","quantity":1,"unit_price":"2","currency_id":"USD"}]')`, store, d1)
	cleaned, err := svc.OperationsDashboard(ctx, owner, store, "MLB", 7)
	if err != nil || cleaned.Metrics.SalesUSD == nil || *cleaned.Metrics.SalesUSD != "10.50" ||
		cleaned.Metrics.SalesOrders != 2 || cleaned.Metrics.ReviewOrders != 3 || cleaned.Metrics.Quantity == nil || *cleaned.Metrics.Quantity != 5 {
		t.Fatalf("duplicate or missing identity was counted, or distinct elements lost: %+v %v", cleaned, err)
	}
	// A same-owner second parent mapping the same child/site/logistics must
	// block both the all-store and single-store read, not expose the sibling.
	exec(`INSERT INTO app.meli_store_connections
	 (id,owner_user_id,seller_id,nickname,marketplaces,marketplaces_status,status,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at)
	 VALUES($1,$2,'902','dashboard-second-fixture','[{"user_id":"111","site_id":"MLB","logistic_type":"remote"}]','verified','connected',decode('aa','hex'),decode('aa','hex'),now()+interval '1 hour')`, secondStore, owner)
	exec(`INSERT INTO app.meli_orders
	 (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,order_items)
	 VALUES($1,'MLB','remote','111','901','paid','USD',999,$2,now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"999","currency_id":"USD"}]')`, secondStore, d1)
	for _, filter := range []string{"", store, secondStore} {
		conflict, err := svc.OperationsDashboard(ctx, owner, filter, "MLB", 7)
		if err != nil || conflict.ScopeAvailable || conflict.Metrics.SalesUSD != nil || conflict.Metrics.OrderCount != nil ||
			len(conflict.StoreRanking) != 0 || len(conflict.ProductSales) != 0 || conflict.Work.Unpurchased != nil {
			t.Fatalf("parent mapping conflict yielded a misleading total: %+v %v", conflict, err)
		}
	}
	exec(`DELETE FROM app.meli_store_connections WHERE id=$1`, secondStore)
	exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":"111","site_id":"MLB","logistic_type":"remote"},{"user_id":"222","site_id":"MLB","logistic_type":"remote"}]' WHERE id=$1`, store)
	ambiguous, err := svc.OperationsDashboard(ctx, owner, store, "MLB", 90)
	if err != nil || ambiguous.ScopeAvailable || ambiguous.Metrics.OrderCount != nil || ambiguous.Work.Unpurchased != nil {
		t.Fatalf("ambiguous identity scope was aggregated: %+v %v", ambiguous, err)
	}
	exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":"111","site_id":"MLB","logistic_type":"remote"},{"user_id":"111","site_id":"MLM","logistic_type":"remote"}]' WHERE id=$1`, store)
	crossSite, err := svc.OperationsDashboard(ctx, owner, store, "MLB", 7)
	if err != nil || crossSite.ScopeAvailable || crossSite.Metrics.OrderCount != nil {
		t.Fatalf("one-site filter concealed conflicting child mapping: %+v %v", crossSite, err)
	}
	exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":"111","site_id":"MLB","logistic_type":"remote"}]' WHERE id=$1`, store)
	exec(`INSERT INTO app.meli_orders
	 (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated)
	 SELECT $1,'MLB','remote','111',(1000000+g)::text,'cancelled','USD',0,$2,now() FROM generate_series(1,$3) g`, store, d1, operationsSalesLimit)
	capped, err := svc.OperationsDashboard(ctx, owner, store, "MLB", 90)
	if err != nil || !capped.Truncated || capped.Metrics.OrderCount != nil || capped.Metrics.SalesUSD != nil ||
		capped.Metrics.ExpectedProfitUSD != nil || len(capped.Trend) != 0 || len(capped.StoreRanking) != 0 ||
		!capped.Work.Truncated || capped.Work.Unpurchased != nil || capped.LastOrderSyncAt != nil {
		t.Fatalf("bound leaked partial financial totals: %+v %v", capped, err)
	}
}
