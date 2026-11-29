package meli

import (
	"errors"
	"testing"
	"time"
)

func TestCalculateOrderProfitFromSellerCenterNet(t *testing.T) {
	observed := time.Date(2026, 11, 29, 1, 48, 0, 0, time.UTC)
	fx := ProfitFXRate{CNYPerUSD: "6.6", Source: dailyFXSource, AsOf: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)}
	net := ConfirmedOrderProfitUSDNet{Amount: "7.90", Source: OrderProfitNetSellerCenter, ObservedAt: observed}
	got, err := CalculateOrderProfit(net, fx, "16.80", "2.00")
	if err != nil || got.NetUSD != "7.90" || got.ProfitCNY != "33.34" || got.ProfitUSD != "5.05" ||
		got.MarginPercent == nil || *got.MarginPercent != "63.9" {
		t.Fatalf("order profit=%+v error=%v", got, err)
	}
	for _, tc := range []struct {
		net      ConfirmedOrderProfitUSDNet
		fx       ProfitFXRate
		purchase string
		packing  string
	}{
		{net, fx, "", "2"},
		{net, fx, "16.8", ""},
		{net, ProfitFXRate{}, "16.8", "2"},
		{ConfirmedOrderProfitUSDNet{Amount: "7.90", Source: "billing_estimate", ObservedAt: observed}, fx, "16.8", "2"},
		{ConfirmedOrderProfitUSDNet{Amount: "7.90", Source: OrderProfitNetSellerCenter}, fx, "16.8", "2"},
		{ConfirmedOrderProfitUSDNet{Amount: "NaN", Source: OrderProfitNetSellerCenter, ObservedAt: observed}, fx, "16.8", "2"},
	} {
		if _, err := CalculateOrderProfit(tc.net, tc.fx, tc.purchase, tc.packing); !errors.Is(err, ErrProfitInputsInvalid) {
			t.Fatalf("invalid order profit input accepted: %v", err)
		}
	}
}
