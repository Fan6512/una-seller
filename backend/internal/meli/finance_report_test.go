package meli

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFinanceReportDates(t *testing.T) {
	now := time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC) // Beijing Dec 27.
	for _, tc := range []struct {
		a, b string
		ok   bool
	}{
		{"2026-09-29", "2026-12-27", true}, {"2026-09-28", "2026-12-27", false},
		{"2026-12-27", "2026-12-27", true}, {"2026-12-28", "2026-12-28", false},
		{"2026-12-27", "2026-12-26", false}, {"2026-02-29", "2026-03-01", false},
		{"2024-02-29", "2024-03-01", true}, {"2026-1-01", "2026-01-02", false},
		{"0000-01-01", "0000-01-01", false}, {"", "2026-12-27", false},
	} {
		if ValidFinanceReportRange(tc.a, tc.b, now) != tc.ok {
			t.Fatalf("range %s %s", tc.a, tc.b)
		}
	}
	a, b, ok := financeReportRange("2026-12-27", "2026-12-27", now)
	if !ok || a.Format(time.RFC3339) != "2026-12-26T16:00:00Z" || b.Format(time.RFC3339) != "2026-12-27T16:00:00Z" {
		t.Fatalf("day boundary %v %v", a, b)
	}
}

func TestFinanceReportSourceAndUnknowns(t *testing.T) {
	now := time.Date(2026, 11, 27, 3, 0, 0, 0, time.UTC)
	qualified, ok := billingEstimatedNet(qualifiedBillingEstimateFixture(), http.StatusUnauthorized, 1)
	if !ok {
		t.Fatal("synthetic billing evidence invalid")
	}
	stored, err := newStoredBillingEstimate(*qualified, "current")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	ns := func(v string) sql.NullString { return sql.NullString{String: v, Valid: true} }
	input := expectedProfitInput{created: now, estimateEligible: true, manualConfirmEligible: true, eligible: true, evidence: "current", estimate: raw,
		purchase: ns("20"), rate: ns("6.6"), source: ns(dailyFXSource), observation: ns("2026-11-26"), packing: ns("5")}
	usd := []byte(`[{"item_id":"MLB1","quantity":1,"unit_price":"0","currency_id":"USD"}]`)
	brl := []byte(`[{"item_id":"MLB1","quantity":1,"unit_price":"123","currency_id":"BRL"}]`)
	var totals financeTotals
	totals.add(financeOrderFact("paid", usd, input))
	input.packing = sql.NullString{}
	totals.add(financeOrderFact("paid", brl, input)) // independent net proof; profit unknown
	input.confirmation, err = json.Marshal(expectedProfitConfirmation{NetUSD: "1.00", ExtraCNY: "0", Source: ExpectedNetSellerCenter, ObservedAt: now, Evidence: "current"})
	if err != nil {
		t.Fatal(err)
	}
	totals.add(financeOrderFact("paid", usd, input)) // manual source outranks estimate and negative profit is real
	totals.add(financeOrderFact("refunded", usd, input))
	totals.add(financeOrderFact("partially_refunded", usd, input))
	totals.add(financeOrderFact("cancelled", usd, input))
	totals.add(financeOrderFact("payment_required", usd, input))
	m := totals.reportMetrics()
	if m.ObservedOrders != 7 || m.PaidOrders != 3 || m.SalesOrders != 2 || m.SalesUSD == nil || *m.SalesUSD != "0.00" ||
		m.Manual.NetOrders != 1 || m.Manual.ProfitOrders != 1 || m.Manual.ProfitCNY == nil || *m.Manual.ProfitCNY != "-13.40" ||
		m.Billing.NetOrders != 2 || m.Billing.ProfitOrders != 1 || m.Billing.ProfitCNY == nil || *m.Billing.ProfitCNY != "4.70" ||
		m.BillingShipmentUnknown != 2 || len(m.ProfitMissing) != 1 || m.ProfitMissing[0] != (FinanceReportReason{"packing_missing", 1}) ||
		m.RefundedOrders != 2 || m.CancelledOrders != 1 || m.OtherOrders != 1 || m.SettlementAvailable || m.SettlementProfitUSD != nil {
		t.Fatalf("incorrect source/coverage: %+v", m)
	}
	empty := (&financeTotals{}).reportMetrics()
	if empty.ObservedOrders != 0 || empty.SalesUSD != nil || empty.Manual.NetUSD != nil || empty.Billing.ProfitCNY != nil || empty.SettlementAvailable || empty.ProfitMissing == nil {
		t.Fatalf("missing money presented as zero: %+v", empty)
	}
}

func TestFinanceReportPostgres(t *testing.T) {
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
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var owner, outsider, store, foreignStore, secondStore string
	for _, target := range []*string{&owner, &outsider, &store, &foreignStore, &secondStore} {
		if err = db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(target); err != nil {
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
	for _, row := range [][3]string{{store, owner, "90010"}, {foreignStore, outsider, "90011"}, {secondStore, owner, "90012"}} {
		mapping := `[{"user_id":"111","site_id":"MLB","logistic_type":"remote"},{"user_id":"112","site_id":"MLM","logistic_type":"remote"}]`
		if row[0] == secondStore {
			mapping = `[{"user_id":"113","site_id":"MLB","logistic_type":"remote"}]`
		}
		exec(`INSERT INTO app.meli_store_connections
   (id,owner_user_id,seller_id,nickname,marketplaces,marketplaces_status,status,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at)
   VALUES($1,$2,$3,'finance-fixture',$4::jsonb,'verified','connected',decode('aa','hex'),decode('aa','hex'),now()+interval '1 hour')`, row[0], row[1], row[2], mapping)
	}
	_, today, _ := salesDay(time.Now())
	start := today.AddDate(0, 0, -2)
	from, _, _ := salesDay(start)
	prev, _, _ := salesDay(start.AddDate(0, 0, -1))
	exec(`INSERT INTO app.meli_orders
 (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,order_items)
 VALUES
 ($1,'MLB','remote','111','901','paid','USD',99999,$2,now(),'[{"item_id":"MLB1","quantity":2,"unit_price":"3.25","currency_id":"USD"}]'),
 ($1,'MLB','remote','111','902','paid','USD',99,$2,now(),'[{"item_id":"MLB2","quantity":1,"unit_price":"50","currency_id":"BRL"}]'),
 ($1,'MLB','remote','111','903','refunded','USD',100,$2,now(),'[]'),
 ($1,'MLB','remote','111','904','cancelled','USD',100,$2,now(),'[]'),
 ($1,'MLB','remote','111','905','payment_required','USD',100,$2,now(),'[]'),
 ($1,'MLB','remote','111','906','paid','USD',10,$2-interval '1 microsecond',now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"10","currency_id":"USD"}]'),
 ($1,'MLB','remote','111','907','paid','USD',10,$2+interval '24 hours',now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"10","currency_id":"USD"}]'),
 ($1,'MLB','remote','222','908','paid','USD',1000,$2,now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"1000","currency_id":"USD"}]'),
 ($3,'MLB','remote','111','901','paid','USD',1000,$2,now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"1000","currency_id":"USD"}]'),
 ($1,'MLM','remote','112','909','paid','USD',8,$2+interval '23 hours 59 minutes',now(),'[{"item_id":"MLM1","quantity":1,"unit_price":"8","currency_id":"USD"}]'),
 ($4,'MLB','remote','113','910','paid','USD',30,$2,now(),'[{"item_id":"MLB1","quantity":1,"unit_price":"30","currency_id":"USD"}]')`, store, start.UTC(), foreignStore, secondStore)
	exec(`UPDATE app.meli_orders SET billing_snapshot=jsonb_build_object('shipment_id','','preview',jsonb_build_object('order_id','901','available',true,'checked_at',now()))
 WHERE store_id=$1 AND order_id='901' AND seller_id='111'`, store)
	exec(`INSERT INTO app.meli_order_purchases (store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny)
 VALUES($1,'MLB','remote','111','901','12345678',30)`, store)
	rate, err := db.Exec(ctx, `INSERT INTO app.daily_usd_cny_rates (accounting_day,observation_day,raw_rate,locked_rate,source)
 VALUES($1::date,$2::date,6.68,6.6,'frankfurter_v2_ecb') ON CONFLICT DO NOTHING`, from, prev)
	if err != nil {
		t.Fatal(err)
	}
	if rate.RowsAffected() == 1 {
		defer db.Exec(context.Background(), `DELETE FROM app.daily_usd_cny_rates WHERE accounting_day=$1::date`, from)
	}
	svc := &Service{db: db, cfg: Config{ClientID: "finance-fixture"}}
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	input, err := svc.GetExpectedOrderProfit(ctx, owner, store, scope, "901")
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := svc.ConfirmExpectedOrderProfit(ctx, owner, store, scope, "901", input.Revision, "7.90", "2", false)
	if err != nil || confirmed.Profit == nil {
		t.Fatalf("synthetic confirmation failed: %v", err)
	}
	t.Run("exact day scope and financial sources", func(t *testing.T) {
		r, err := svc.FinanceReport(ctx, owner, store, "MLB", from, from)
		if err != nil || !r.ScopeAvailable || r.Truncated || !r.CacheOnly || r.Metrics == nil || len(r.Rows) != 1 {
			t.Fatalf("report unavailable: %+v %v", r, err)
		}
		m := r.Metrics
		if m.ObservedOrders != 5 || m.PaidOrders != 2 || m.SalesOrders != 1 || m.SalesUSD == nil || *m.SalesUSD != "6.50" ||
			m.Manual.NetOrders != 1 || m.Manual.NetUSD == nil || *m.Manual.NetUSD != "7.90" ||
			m.Manual.ProfitOrders != 1 || m.Manual.ProfitUSD == nil || *m.Manual.ProfitUSD != confirmed.Profit.ProfitUSD ||
			m.Manual.ProfitCNY == nil || *m.Manual.ProfitCNY != confirmed.Profit.ProfitCNY || m.Billing.NetOrders != 0 || m.Billing.NetUSD != nil ||
			m.RefundedOrders != 1 || m.CancelledOrders != 1 || m.OtherOrders != 1 || m.SettlementAvailable || m.SettlementProfitUSD != nil ||
			r.Rows[0].StoreID != store || r.Rows[0].Site != "MLB" || r.Rows[0].Logistic != "remote" {
			t.Fatalf("unexpected observed metrics: %+v", m)
		}
	})
	t.Run("all and exact site and vacant window", func(t *testing.T) {
		r, err := svc.FinanceReport(ctx, owner, "", "", from, from)
		if err != nil || r.Metrics == nil || r.Metrics.ObservedOrders != 7 || *r.Metrics.SalesUSD != "44.50" || len(r.Rows) != 3 {
			t.Fatalf("multi group: %+v %v", r, err)
		}
		r, err = svc.FinanceReport(ctx, owner, "", "MLM", from, from)
		if err != nil || r.Metrics == nil || r.Metrics.PaidOrders != 1 || *r.Metrics.SalesUSD != "8.00" || len(r.Rows) != 1 {
			t.Fatalf("site: %+v %v", r, err)
		}
		earlier, _, _ := salesDay(start.AddDate(0, 0, -5))
		r, err = svc.FinanceReport(ctx, owner, store, "MLB", earlier, earlier)
		if err != nil || !r.ScopeAvailable || r.Metrics == nil || r.Metrics.ObservedOrders != 0 || r.Metrics.SalesUSD != nil || len(r.Rows) != 0 {
			t.Fatalf("vacant: %+v %v", r, err)
		}
	})
	t.Run("foreign, revoked, wrong site, ambiguous scope", func(t *testing.T) {
		unknown := func(o, s, site string) {
			t.Helper()
			r, err := svc.FinanceReport(ctx, o, s, site, from, from)
			if err != nil || r.ScopeAvailable || r.Metrics != nil || len(r.Rows) != 0 {
				t.Fatalf("scope leaked: %+v %v", r, err)
			}
		}
		unknown(outsider, store, "MLB")
		unknown(owner, foreignStore, "")
		unknown(owner, store, "MCO")
		exec(`UPDATE app.meli_store_connections SET status='reauth_required' WHERE id=$1`, secondStore)
		unknown(owner, "", "")
		unknown(owner, secondStore, "")
		exec(`UPDATE app.meli_store_connections SET status='connected',marketplaces='[]' WHERE id=$1`, secondStore)
		unknown(owner, "", "")
		unknown(owner, secondStore, "")
		exec(`UPDATE app.meli_store_connections SET status='connected',marketplaces='[{"user_id":"111","site_id":"MLB","logistic_type":"remote"}]' WHERE id=$1`, secondStore)
		unknown(owner, store, "MLB")
		unknown(owner, "", "")
		exec(`UPDATE app.meli_store_connections SET marketplaces='[{"user_id":"113","site_id":"MLB","logistic_type":"remote"}]' WHERE id=$1`, secondStore)
	})
	t.Run("cap refuses partial projection", func(t *testing.T) {
		exec(`INSERT INTO app.meli_orders (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated)
   SELECT $1,'MLB','remote','111',(1000000+g)::text,'cancelled','USD',0,$2,now() FROM generate_series(1,$3) g`, store, start, operationsSalesLimit)
		r, err := svc.FinanceReport(ctx, owner, store, "MLB", from, from)
		if err != nil || !r.Truncated || r.Metrics != nil || len(r.Rows) != 0 {
			t.Fatalf("cap leak: %+v %v", r, err)
		}
	})
}
