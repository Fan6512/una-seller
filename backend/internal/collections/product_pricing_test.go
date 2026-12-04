package collections

import (
	"encoding/json"
	"testing"
	"time"
)

func pricingFixture() ProductPricingSettings {
	return ProductPricingSettings{PackageFeeCNY: "2", Revision: 1, FXMode: "manual", FX: ProductPricingFX{Mode: "manual", Available: true, Rate: "7", Source: "manual"},
		Tiers: []ProductPricingTier{{MinPurchaseCNY: "0", MaxPurchaseCNY: new("100"), ProfitRatePercent: "20"}, {MinPurchaseCNY: "100", ProfitRatePercent: "30"}}}
}

func TestProductPricingDecimalPackageContext(t *testing.T) {
	// quoteTarget unit inputs only: product/SKU callers always pass one item cost
	// with packages=1, so these cases do not model a combined multi-item quote.
	for _, tc := range []struct {
		name, cost, fee, profit, fx string
		packages                    int
		want                        string
	}{
		{"one item one package", "10", "2", "20", "7", 1, "2.0571"},
		{"higher cost one package fee", "30", "2", "20", "7", 1, "5.4857"},
		{"highest cost one package fee", "50", "2", "20", "7", 1, "8.9143"},
		{"explicit package count two", "30", "2", "20", "7", 2, "5.8286"},
		{"final half rounds once", "0.0001", "0", "0", "2", 1, "0.0001"},
		{"no intermediate rounding", "0.0001", "0.0001", "33.3333", "3.123456", 1, "0.0001"},
		{"large exact decimals", "999999999999.9999", "0.0001", "99.9999", "9.999999", 1, "199999919999.9920"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := quoteTarget(tc.cost, tc.fee, tc.profit, tc.fx, tc.packages)
			if err != nil || got != tc.want {
				t.Fatalf("got %q err=%v want %s", got, err, tc.want)
			}
		})
	}
	for _, n := range []int{0, -1} {
		if _, err := quoteTarget("1", "2", "20", "7", n); err == nil {
			t.Fatal("inferred package count")
		}
	}
	if _, err := quoteTarget("1", "2", "20", "0", 1); err == nil {
		t.Fatal("invalid FX accepted")
	}
}

func TestProductPricingInheritanceModesAndSnapshot(t *testing.T) {
	s := pricingFixture()
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	f := ListingFields{PurchasePrice: "99.9999", PurchaseCurrency: "CNY", Variants: &[]ListingVariant{
		{VariantID: "a"}, {VariantID: "b", PurchaseCostCNY: new("100")}, {VariantID: "c", TargetNetProceedsUSD: new("12.3456")},
	}}
	got := priceListing(s, f, ListingFields{}, false, now)
	if got.Pricing.Basis.Tier.ProfitRatePercent != "20" || *got.TargetNetProceedsUSD != "17.4857" {
		t.Fatalf("base: %+v", got.Pricing)
	}
	rows := *got.Variants
	if *rows[0].TargetNetProceedsUSD != *got.TargetNetProceedsUSD || rows[0].Pricing.Basis.CostSource != "product" {
		t.Fatal("inherit cost")
	}
	if *rows[1].TargetNetProceedsUSD != "18.9429" || rows[1].Pricing.Basis.Tier.ProfitRatePercent != "30" {
		t.Fatal("independent boundary")
	}
	if rows[2].Pricing.Mode != "manual" || *rows[2].TargetNetProceedsUSD != "12.3456" {
		t.Fatal("legacy manual lost")
	}
	if f.Pricing != nil || (*f.Variants)[0].Pricing != nil {
		t.Fatal("mutated input")
	}
	s.PackageFeeCNY = "9"
	s.Revision = 2
	s.FX.Rate = "6"
	updated := priceListing(s, got, got, false, now.Add(time.Hour))
	if *updated.TargetNetProceedsUSD == *got.TargetNetProceedsUSD || *(*updated.Variants)[2].TargetNetProceedsUSD != "12.3456" {
		t.Fatal("refresh auto/manual isolation")
	}
	frozen := priceListing(s, got, got, true, now.Add(time.Hour))
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(frozen)
	if string(a) != string(b) {
		t.Fatal("frozen snapshot changed")
	}
	frozen.Pricing = &ProductPricingState{Mode: "auto", RestoreAuto: true}
	(*frozen.Variants)[2].Pricing = &ProductPricingState{Mode: "auto", RestoreAuto: true}
	restored := priceListing(s, frozen, got, true, now.Add(time.Hour))
	if restored.Pricing.RestoreAuto || restored.Pricing.Basis.SettingsRevision != 2 || (*restored.Variants)[2].Pricing.Mode != "auto" {
		t.Fatal("restore auto failed")
	}
	if *(*restored.Variants)[1].TargetNetProceedsUSD != *rows[1].TargetNetProceedsUSD {
		t.Fatal("restoring one row changed another snapshot")
	}
	// A product manual target never becomes an inherited SKU target.
	f.TargetNetProceedsUSD = new("999")
	manual := priceListing(s, f, ListingFields{}, false, now)
	if *manual.TargetNetProceedsUSD != "999" || *(*manual.Variants)[0].TargetNetProceedsUSD == "999" {
		t.Fatal("inherited manual target instead of cost")
	}
}

func TestProductPricingMissingInputsAndUntrustedBasis(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*ProductPricingSettings, *ListingFields)
		reason string
	}{
		{"no cost", func(_ *ProductPricingSettings, f *ListingFields) { f.PurchasePrice = "" }, "purchase_missing"},
		{"unknown currency", func(_ *ProductPricingSettings, f *ListingFields) { f.PurchaseCurrency = "USD" }, "purchase_missing"},
		{"no settings", func(s *ProductPricingSettings, _ *ListingFields) { s.Revision = 0 }, "settings_missing"},
		{"no tiers", func(s *ProductPricingSettings, _ *ListingFields) { s.Tiers = nil }, "tier_missing"},
		{"no rate", func(s *ProductPricingSettings, _ *ListingFields) { s.FX.Available = false }, "fx_missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := pricingFixture()
			f := ListingFields{PurchasePrice: "10", PurchaseCurrency: "CNY", TargetNetProceedsUSD: new("99"), Pricing: &ProductPricingState{Mode: "auto"}}
			tc.change(&s, &f)
			got := priceListing(s, f, ListingFields{}, false, time.Now())
			if got.TargetNetProceedsUSD != nil || got.Pricing.Reason != tc.reason {
				t.Fatalf("%+v", got.Pricing)
			}
		})
	}
	f := ListingFields{PurchasePrice: "10", PurchaseCurrency: "CNY", Pricing: &ProductPricingState{Mode: "auto", Basis: &ProductPricingBasis{AlgorithmVersion: 999}}}
	got := priceListing(pricingFixture(), f, ListingFields{}, false, time.Now())
	if got.Pricing.Basis.AlgorithmVersion != 1 {
		t.Fatal("trusted client basis")
	}
	old := got
	got.Pricing = nil
	got.TargetNetProceedsUSD = new("123")
	edited := priceListing(pricingFixture(), got, old, false, time.Now())
	if edited.Pricing.Mode != "manual" || *edited.TargetNetProceedsUSD != "123" {
		t.Fatal("legacy manual edit discarded")
	}
	for _, mode := range []string{"", "unknown"} {
		f.Pricing = &ProductPricingState{Mode: mode}
		if f.Validate() == nil {
			t.Fatal("invalid mode accepted")
		}
	}
}

func TestProductPricingLegacyIdentityUpgradeKeepsFrozenBasis(t *testing.T) {
	s := pricingFixture()
	legacy := ListingFields{PurchasePrice: "10", PurchaseCurrency: "CNY", Variants: &[]ListingVariant{{SellerSKU: "legacy", Pricing: &ProductPricingState{Mode: "auto"}}}}
	old := priceListing(s, legacy, ListingFields{}, false, time.Now())
	upgraded := old
	rows := append([]ListingVariant(nil), (*old.Variants)...)
	rows[0].VariantID = "new-server-id"
	upgraded.Variants = &rows
	s.Revision = 2
	s.PackageFeeCNY = "90"
	got := priceListing(s, upgraded, old, true, time.Now())
	if (*got.Variants)[0].Pricing.Basis.SettingsRevision != 1 || *(*got.Variants)[0].TargetNetProceedsUSD != *(*old.Variants)[0].TargetNetProceedsUSD {
		t.Fatal("adding stable identity rewrote a frozen legacy snapshot")
	}
}

// Product and SKU quotes are independent: each one adds exactly one package fee
// to its own purchase cost. There is no combined-quote context in this path, so
// two products sharing a parcel must not aggregate into one 52 CNY quote.
func TestProductPricingEachProductAddsOnePackageFee(t *testing.T) {
	s := ProductPricingSettings{PackageFeeCNY: "2", Revision: 1, FXMode: "manual", FX: ProductPricingFX{Mode: "manual", Available: true, Rate: "1", Source: "manual"},
		Tiers: []ProductPricingTier{{MinPurchaseCNY: "0", ProfitRatePercent: "0"}}}
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, cost, want string
	}{
		{"A 20+2", "20", "22.0000"},
		{"B 30+2", "30", "32.0000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := priceListing(s, ListingFields{PurchasePrice: tc.cost, PurchaseCurrency: "CNY"}, ListingFields{}, false, now)
			if got.Pricing == nil || got.Pricing.Mode != "auto" || got.Pricing.Basis == nil {
				t.Fatalf("quote %s CNY: %+v", tc.cost, got.Pricing)
			}
			if got.Pricing.Basis.PackageCount != 1 || got.Pricing.Basis.PackingFeePerPackageCNY != "2" {
				t.Fatalf("quote %s CNY basis: %+v", tc.cost, got.Pricing.Basis)
			}
			if got.TargetNetProceedsUSD == nil || *got.TargetNetProceedsUSD != tc.want {
				t.Fatalf("quote %s CNY: %v want %s", tc.cost, got.TargetNetProceedsUSD, tc.want)
			}
		})
	}
	variants := []ListingVariant{{VariantID: "a", PurchaseCostCNY: new("20")}, {VariantID: "b", PurchaseCostCNY: new("30")}}
	both := priceListing(s, ListingFields{PurchaseCurrency: "CNY", Variants: &variants}, ListingFields{}, false, now)
	rows := *both.Variants
	for i, want := range []string{"22.0000", "32.0000"} {
		if rows[i].TargetNetProceedsUSD == nil || *rows[i].TargetNetProceedsUSD != want {
			t.Fatalf("variant %d quote: %v want %s", i, rows[i].TargetNetProceedsUSD, want)
		}
		if rows[i].Pricing == nil || rows[i].Pricing.Basis == nil {
			t.Fatalf("variant %d basis missing", i)
		}
		if rows[i].Pricing.Basis.PackageCount != 1 || rows[i].Pricing.Basis.PackingFeePerPackageCNY != "2" {
			t.Fatalf("variant %d basis: %+v", i, rows[i].Pricing.Basis)
		}
	}
}
