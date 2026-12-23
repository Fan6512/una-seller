package meli

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestOrderProfitConfirmationAndCostRevision(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_orders
	(store_id,site_id,logistic_type,seller_id,order_id,pack_id,shipment_id,status,currency_id,total_amount,date_created,last_updated)
	VALUES($1::uuid,'MLB','remote','987654','2000019697477114','2000016187328071','shipment-fin02b','paid','USD',67.23,
	TIMESTAMPTZ '2026-11-22 03:01:35+08',now())`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_order_purchases
	(store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny,cost_source)
	VALUES($1::uuid,'MLB','remote','987654','2000019697477114','5127617306351014126',16.80,'manual')`, store); err != nil {
		t.Fatal(err)
	}
	rateWrite, err := db.Exec(ctx, `INSERT INTO app.daily_usd_cny_rates
	(accounting_day,observation_day,raw_rate,locked_rate,source)
	VALUES('2026-11-22','2026-11-20',6.6777,6.6,$1)
	ON CONFLICT (accounting_day) DO NOTHING`, dailyFXSource)
	if err != nil {
		t.Fatal(err)
	}
	if rateWrite.RowsAffected() == 1 {
		defer db.Exec(context.Background(), `DELETE FROM app.daily_usd_cny_rates WHERE accounting_day='2026-11-22'`)
	}
	before, err := s.GetOrderProfit(ctx, owner, store, scope, "2000019697477114")
	if err != nil || !before.CanEdit || before.Reason != "net_unconfirmed" ||
		before.PurchaseCNY == nil || *before.PurchaseCNY != "16.8" ||
		before.FX == nil || before.FX.CNYPerUSD != "6.6" {
		t.Fatalf("initial order profit=%+v error=%v", before, err)
	}
	if _, err := s.SetStoreOperationPreference(ctx, owner, store, "read_only", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveOrderProfit(ctx, owner, store, scope, "2000019697477114", before.Revision, "7.90", "2.00", false, true); !errors.Is(err, ErrStoreReadOnly) {
		t.Fatal("protected profit edited", err)
	}
	if _, err := s.SetStoreOperationPreference(ctx, owner, store, "read_only", false); err != nil {
		t.Fatal(err)
	}
	got, err := s.SaveOrderProfit(ctx, owner, store, scope, "2000019697477114",
		before.Revision, "7.90", "2.00", false, true)
	if err != nil || got.Profit == nil || got.Profit.ProfitCNY != "33.34" ||
		got.NetUSD == nil || *got.NetUSD != "7.90" ||
		got.PackingCostCNY == nil || *got.PackingCostCNY != "2" {
		t.Fatalf("saved order profit=%+v error=%v", got, err)
	}
	if _, err := s.SaveOrderProfit(ctx, owner, store, scope, "2000019697477114",
		before.Revision, "7.90", "2.00", false, true); !errors.Is(err, ErrOrderProfitConflict) {
		t.Fatalf("stale revision was accepted: %v", err)
	}
	latest, err := s.GetOrderProfit(ctx, owner, store, scope, "2000019697477114")
	if err != nil || latest.Profit == nil || latest.Profit.ProfitCNY != "33.34" {
		t.Fatalf("latest order profit=%+v error=%v", latest, err)
	}
	if _, err := s.GetOrderProfit(ctx, "550e8400-e29b-41d4-a716-446655440000", store, scope, "2000019697477114"); !errors.Is(err, ErrOrderNotFound) {
		t.Fatalf("cross-owner order profit read: %v", err)
	}
}
