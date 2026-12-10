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

func TestExpectedBillingAndConfirmedOrderProfitShareExactArithmetic(t *testing.T) {
	observed := time.Date(2026, 11, 29, 1, 48, 0, 0, time.UTC)
	fx := ProfitFXRate{CNYPerUSD: "6.6", Source: dailyFXSource, AsOf: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)}
	cases := []struct {
		amount, purchase, packing, profitUSD, profitCNY string
	}{
		{"7.90", "16.80", "2.00", "5.05", "33.34"},
		{"8.99", "56.00", "7.00", "-0.56", "-3.67"},
		{"7.90", "16.80", "0", "5.35", "35.34"},
	}
	for _, tc := range cases {
		expected, err := EstimateProfitFromExpectedNet(
			ConfirmedExpectedUSDNet{Amount: tc.amount, Source: ExpectedNetSellerCenter, ObservedAt: observed},
			fx, tc.purchase, tc.packing)
		if err != nil {
			t.Fatalf("expected profit: %+v %v", expected, err)
		}
		billing, err := EstimateProfitFromBillingNet(
			BillingEstimatedUSDNet{Amount: tc.amount, Source: ExpectedNetBillingEstimate, ObservedAt: observed},
			fx, tc.purchase, tc.packing)
		if err != nil {
			t.Fatalf("billing estimate: %+v %v", billing, err)
		}
		confirmed, err := CalculateOrderProfit(
			ConfirmedOrderProfitUSDNet{Amount: tc.amount, Source: OrderProfitNetSellerCenter, ObservedAt: observed},
			fx, tc.purchase, tc.packing)
		if err != nil {
			t.Fatalf("confirmed order profit: %+v %v", confirmed, err)
		}
		if expected.NetUSD != billing.NetUSD || expected.ProfitUSD != billing.ProfitUSD ||
			expected.ProfitCNY != billing.ProfitCNY || expected.NetUSD != confirmed.NetUSD ||
			expected.ProfitUSD != confirmed.ProfitUSD || expected.ProfitCNY != confirmed.ProfitCNY ||
			expected.MarginPercent == nil || billing.MarginPercent == nil || confirmed.MarginPercent == nil ||
			*expected.MarginPercent != *billing.MarginPercent || *expected.MarginPercent != *confirmed.MarginPercent ||
			expected.ProfitUSD != tc.profitUSD || expected.ProfitCNY != tc.profitCNY {
			t.Fatalf("expected, billing and confirmed arithmetic diverged for %+v: expected=%+v billing=%+v confirmed=%+v", tc, expected, billing, confirmed)
		}
	}
}


func TestProfitBoundaryZeroNetAndZeroFX(t *testing.T) {
	observed := time.Date(2026, 11, 29, 1, 48, 0, 0, time.UTC)
	fx := ProfitFXRate{CNYPerUSD: "6.6", Source: dailyFXSource, AsOf: observed}
	zeroNet, err := EstimateProfitFromExpectedNet(
		ConfirmedExpectedUSDNet{Amount: "0", Source: ExpectedNetSellerCenter, ObservedAt: observed},
		fx, "0", "0")
	if err != nil || zeroNet.NetUSD != "0.00" || zeroNet.MarginPercent != nil {
		t.Fatalf("zero net must remain valid without a margin: %+v %v", zeroNet, err)
	}
	fx.CNYPerUSD = "0"
	if _, err := EstimateProfitFromExpectedNet(
		ConfirmedExpectedUSDNet{Amount: "7.90", Source: ExpectedNetSellerCenter, ObservedAt: observed},
		fx, "0", "0"); err != ErrProfitInputsInvalid {
		t.Fatalf("zero FX rate must be rejected, got %v", err)
	}
}
