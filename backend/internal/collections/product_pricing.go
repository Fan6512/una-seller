package collections

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
)

type ProductPricingTier struct {
	MinPurchaseCNY    string  `json:"min_purchase_cny"`
	MaxPurchaseCNY    *string `json:"max_purchase_cny,omitempty"`
	ProfitRatePercent string  `json:"profit_rate_percent"`
}

type ProductPricingFX struct {
	Mode           string `json:"mode"`
	Available      bool   `json:"available"`
	Rate           string `json:"rate,omitempty"`
	Source         string `json:"source,omitempty"`
	AccountingDay  string `json:"accounting_day,omitempty"`
	ObservationDay string `json:"observation_day,omitempty"`
}

type ProductPricingSettings struct {
	PackageFeeCNY string               `json:"package_fee_cny"`
	FXMode        string               `json:"fx_mode"`
	ManualFXRate  string               `json:"manual_fx_rate,omitempty"`
	Tiers         []ProductPricingTier `json:"tiers"`
	Revision      int64                `json:"revision"`
	FX            ProductPricingFX     `json:"fx"`
}

type pricingQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Read settings and the locked rate in one statement, including inside Promote's transaction.
func ReadProductPricingSettings(ctx context.Context, q pricingQuery, owner string) (ProductPricingSettings, error) {
	var s ProductPricingSettings
	var tiers []byte
	var manualObservationDay string
	err := q.QueryRow(ctx, `SELECT COALESCE(trim_scale(s.package_fee_cny)::text,'0'),
		COALESCE(s.fx_mode,'auto'),COALESCE(trim_scale(s.manual_fx_rate)::text,''),
		COALESCE(s.tiers,'[]'::jsonb),COALESCE(s.revision,0),
		COALESCE(trim_scale(f.locked_rate)::text,''),COALESCE(f.source,''),
		COALESCE(f.accounting_day::text,''),COALESCE(f.observation_day::text,''),
 COALESCE((s.updated_at AT TIME ZONE 'Asia/Shanghai')::date::text,'')
		FROM (SELECT 1) anchor
		LEFT JOIN app.user_product_pricing_settings s ON s.owner_user_id=$1::uuid
		LEFT JOIN app.daily_usd_cny_rates f ON f.accounting_day=(now() AT TIME ZONE 'Asia/Shanghai')::date`, owner).
		Scan(&s.PackageFeeCNY, &s.FXMode, &s.ManualFXRate, &tiers, &s.Revision, &s.FX.Rate, &s.FX.Source, &s.FX.AccountingDay, &s.FX.ObservationDay, &manualObservationDay)
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(tiers, &s.Tiers); err != nil {
		return s, err
	}
	s.FX.Mode = s.FXMode
	if s.FXMode == "manual" {
		s.FX = ProductPricingFX{Mode: "manual", Rate: s.ManualFXRate, Source: "manual", ObservationDay: manualObservationDay}
	}
	s.FX.Available = s.FX.Rate != ""
	return s, nil
}

type ProductPricingBasis struct {
	PurchaseCNY             string              `json:"purchase_cny"`
	CostSource              string              `json:"cost_source"`
	Tier                    *ProductPricingTier `json:"tier,omitempty"`
	PackingFeePerPackageCNY string              `json:"packing_fee_per_package_cny"`
	PackingFeeUnit          string              `json:"packing_fee_unit"`
	PackageCount            int                 `json:"package_count"`
	FX                      ProductPricingFX    `json:"fx"`
	SettingsRevision        int64               `json:"settings_revision"`
	CalculatedAt            time.Time           `json:"calculated_at"`
	AlgorithmVersion        int                 `json:"algorithm_version"`
}

type ProductPricingState struct {
	Mode   string               `json:"mode"`
	Reason string               `json:"reason,omitempty"`
	Basis  *ProductPricingBasis `json:"basis,omitempty"`
	// Command only; cleared before persistence. Product-box auto values otherwise stay frozen.
	RestoreAuto bool `json:"restore_auto,omitempty"`
}

func validPricingState(p *ProductPricingState) bool {
	return p == nil || ((p.Mode == "auto" || p.Mode == "manual") && (!p.RestoreAuto || p.Mode == "auto"))
}

func pricingMode(p *ProductPricingState, target *string) string {
	if p != nil {
		return p.Mode
	}
	if target != nil {
		return "manual"
	}
	return "auto"
}

// One invocation prices one quote/package context, never each item in an order.
// Multiple actual packages require an explicit evidenced count from the caller.
func quoteTarget(purchase, fee, percent, fx string, packages int) (string, error) {
	c, ok := new(big.Rat).SetString(purchase)
	if !ok || c.Sign() < 0 {
		return "", errors.New("invalid purchase")
	}
	f, ok := new(big.Rat).SetString(fee)
	if !ok || f.Sign() < 0 || packages < 1 {
		return "", errors.New("invalid package context")
	}
	m, ok := new(big.Rat).SetString(percent)
	if !ok || m.Sign() < 0 || m.Cmp(big.NewRat(100, 1)) >= 0 {
		return "", errors.New("invalid profit rate")
	}
	r, ok := new(big.Rat).SetString(fx)
	if !ok || r.Sign() <= 0 {
		return "", errors.New("invalid FX")
	}
	total := new(big.Rat).Add(c, new(big.Rat).Mul(f, big.NewRat(int64(packages), 1)))
	total.Mul(total, new(big.Rat).Add(big.NewRat(1, 1), new(big.Rat).Quo(m, big.NewRat(100, 1))))
	total.Quo(total, r)
	// Rat.FloatString rounds half away from zero, once, at the persisted USD boundary.
	value := total.FloatString(4)
	if !moneyPattern.MatchString(value) {
		return "", errors.New("target out of range")
	}
	return value, nil
}

func computeProductPrice(s ProductPricingSettings, cost, source string, state *ProductPricingState, target *string, now time.Time) (*ProductPricingState, *string) {
	mode := pricingMode(state, target)
	b := &ProductPricingBasis{PurchaseCNY: cost, CostSource: source, PackingFeePerPackageCNY: s.PackageFeeCNY,
		PackingFeeUnit: "per_package", PackageCount: 1, FX: s.FX, SettingsRevision: s.Revision, CalculatedAt: now, AlgorithmVersion: 1}
	result := &ProductPricingState{Mode: mode, Basis: b}
	c, ok := new(big.Rat).SetString(cost)
	if ok && c.Sign() >= 0 {
		for i := range s.Tiers {
			t := s.Tiers[i]
			lo, lok := new(big.Rat).SetString(t.MinPurchaseCNY)
			if !lok || c.Cmp(lo) < 0 {
				continue
			}
			if t.MaxPurchaseCNY != nil {
				hi, hok := new(big.Rat).SetString(*t.MaxPurchaseCNY)
				if !hok || c.Cmp(hi) >= 0 {
					continue
				}
			}
			b.Tier = &t
			break
		}
	}
	if mode == "manual" {
		result.Reason = "manual"
		return result, target
	}
	if cost == "" || !ok || c.Sign() < 0 {
		result.Reason = "purchase_missing"
		return result, nil
	}
	if s.Revision == 0 {
		result.Reason = "settings_missing"
		return result, nil
	}
	if b.Tier == nil {
		result.Reason = "tier_missing"
		return result, nil
	}
	if !s.FX.Available {
		result.Reason = "fx_missing"
		return result, nil
	}
	value, err := quoteTarget(cost, s.PackageFeeCNY, b.Tier.ProfitRatePercent, s.FX.Rate, 1)
	if err != nil {
		result.Reason = "inputs_invalid"
		return result, nil
	}
	result.Reason = "ready"
	return result, &value
}

// Client-supplied basis is never authoritative. Preserve saved snapshots for product-box edits.
func retainProductPrice(next *ProductPricingState, value *string, old *ProductPricingState, oldValue *string, frozen bool) (*ProductPricingState, *string, bool) {
	mode := pricingMode(next, value)
	if next == nil && old != nil {
		if value == nil || (oldValue != nil && *value == *oldValue) {
			mode = old.Mode
		} else {
			mode = "manual"
		}
	}
	if frozen && mode == "auto" && old != nil && (next == nil || !next.RestoreAuto) {
		return old, oldValue, true
	}
	if mode == "manual" && old != nil && old.Mode == "manual" && oldValue != nil && value != nil && *oldValue == *value {
		return old, oldValue, true
	}
	return &ProductPricingState{Mode: mode}, value, false
}

func priceListing(s ProductPricingSettings, fields, previous ListingFields, frozen bool, now time.Time) ListingFields {
	fields = *fields.normalizedCopy()
	apply := func(cost, source string, next *ProductPricingState, value *string, old *ProductPricingState, oldValue *string) (*ProductPricingState, *string) {
		p, v, keep := retainProductPrice(next, value, old, oldValue, frozen)
		if keep {
			return p, v
		}
		return computeProductPrice(s, cost, source, p, v, now)
	}
	cost := fields.PurchasePrice
	if fields.PurchaseCurrency != "CNY" {
		cost = ""
	}
	fields.Pricing, fields.TargetNetProceedsUSD = apply(cost, "product", fields.Pricing, fields.TargetNetProceedsUSD, previous.Pricing, previous.TargetNetProceedsUSD)
	if fields.Variants != nil {
		rows := append([]ListingVariant(nil), (*fields.Variants)...)
		for i := range rows {
			v := &rows[i]
			c, source := cost, "product"
			if v.PurchaseCostCNY != nil && *v.PurchaseCostCNY != "" {
				c, source = *v.PurchaseCostCNY, "sku"
			}
			var old ListingVariant
			if previous.Variants != nil {
				for _, o := range *previous.Variants {
					if (v.VariantID != "" && v.VariantID == o.VariantID) || (v.VariantID == "" && o.VariantID == "" && sameLegacyVariant(*v, o)) {
						old = o
						break
					}
				}
			}
			v.Pricing, v.TargetNetProceedsUSD = apply(c, source, v.Pricing, v.TargetNetProceedsUSD, old.Pricing, old.TargetNetProceedsUSD)
		}
		fields.Variants = &rows
	}
	return fields
}

func priceListingWithSettings(ctx context.Context, q pricingQuery, owner string, fields, previous ListingFields, frozen bool) (ListingFields, error) {
	if frozen && fields.Variants != nil && previous.Variants != nil {
		for _, v := range *fields.Variants {
			if v.VariantID != "" {
				continue
			}
			matches := 0
			for _, o := range *previous.Variants {
				if o.Pricing != nil && sameLegacyVariant(v, o) {
					matches++
				}
			}
			if matches > 1 {
				return ListingFields{}, ErrVariantUpgradeRequired
			}
		}
	}
	s, err := ReadProductPricingSettings(ctx, q, owner)
	if err != nil {
		return ListingFields{}, err
	}
	return priceListing(s, fields, previous, frozen, time.Now().UTC()), nil
}
