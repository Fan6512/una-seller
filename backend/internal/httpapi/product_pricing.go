package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	productPricingMoneyPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,4})?$`)
	productPricingFXPattern    = regexp.MustCompile(`^(0|[1-9][0-9]{0,3})(\.[0-9]{1,6})?$`)
	productPricingRatePattern  = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})(\.[0-9]{1,4})?$`)
)

type productPricingTier struct {
	MinPurchaseCNY    string  `json:"min_purchase_cny"`
	MaxPurchaseCNY    *string `json:"max_purchase_cny,omitempty"`
	ProfitRatePercent string  `json:"profit_rate_percent"`
}

type productPricingSettingsInput struct {
	Revision      *int64               `json:"revision"`
	PackageFeeCNY string               `json:"package_fee_cny"`
	FXMode        string               `json:"fx_mode"`
	ManualFXRate  string               `json:"manual_fx_rate,omitempty"`
	Tiers         []productPricingTier `json:"tiers"`
}

type productPricingFX struct {
	Mode           string `json:"mode"`
	Available      bool   `json:"available"`
	Rate           string `json:"rate,omitempty"`
	Source         string `json:"source,omitempty"`
	AccountingDay  string `json:"accounting_day,omitempty"`
	ObservationDay string `json:"observation_day,omitempty"`
}

type productPricingSettingsResponse struct {
	PackageFeeCNY string               `json:"package_fee_cny"`
	FXMode        string               `json:"fx_mode"`
	ManualFXRate  string               `json:"manual_fx_rate,omitempty"`
	Tiers         []productPricingTier `json:"tiers"`
	Revision      int64                `json:"revision"`
	FX            productPricingFX     `json:"fx"`
}

func (a collectionAPI) productPricingSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := a.owner(w, r)
	if !ok {
		return
	}

	switch r.Method {
	case http.MethodGet:
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		result, err := a.readProductPricingSettings(ctx, owner)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "商品定价设置暂时不可读取")
			return
		}
		writeJSON(w, http.StatusOK, result)
	case http.MethodPut:
		if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
			writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var input productPricingSettingsInput
		if err := decoder.Decode(&input); err != nil {
			writeError(w, http.StatusBadRequest, "商品定价设置 JSON 无效")
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			writeError(w, http.StatusBadRequest, "商品定价设置包含多余数据")
			return
		}
		if input.Revision == nil || *input.Revision < 0 {
			writeError(w, http.StatusBadRequest, "缺少有效的 revision")
			return
		}
		normalizeProductPricingSettings(&input)
		if err := validateProductPricingSettings(input); err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if input.Tiers == nil {
			input.Tiers = []productPricingTier{}
		}
		tiersJSON, err := json.Marshal(input.Tiers)
		if err != nil {
			writeError(w, http.StatusBadRequest, "利润率档位无法编码")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		tx, err := a.store.DB.Begin(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "商品定价设置未保存")
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err = tx.Exec(ctx, `INSERT INTO app.users(id) VALUES($1::uuid) ON CONFLICT (id) DO NOTHING`, owner); err != nil {
			writeError(w, http.StatusInternalServerError, "商品定价设置未保存")
			return
		}
		var revision int64
		if *input.Revision == 0 {
			err = tx.QueryRow(ctx, `
INSERT INTO app.user_product_pricing_settings
	(owner_user_id, package_fee_cny, fx_mode, manual_fx_rate, tiers, revision)
VALUES
	($1::uuid, $2::numeric, $3, NULLIF($4, '')::numeric, $5::jsonb, 1)
ON CONFLICT (owner_user_id) DO NOTHING
RETURNING revision`, owner, input.PackageFeeCNY, input.FXMode, input.ManualFXRate, string(tiersJSON)).Scan(&revision)
		} else {
			err = tx.QueryRow(ctx, `
UPDATE app.user_product_pricing_settings
SET package_fee_cny = $2::numeric,
    fx_mode = $3,
    manual_fx_rate = NULLIF($4, '')::numeric,
    tiers = $5::jsonb,
    revision = revision + 1,
    updated_at = now()
WHERE owner_user_id = $1::uuid
  AND revision = $6
RETURNING revision`, owner, input.PackageFeeCNY, input.FXMode, input.ManualFXRate, string(tiersJSON), *input.Revision).Scan(&revision)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "商品定价设置已在其他位置更新，请重新读取后再保存",
				"code":  "PRODUCT_PRICING_CONFLICT",
			})
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "商品定价设置未保存")
			return
		}
		if err = tx.Commit(ctx); err != nil {
			writeError(w, http.StatusInternalServerError, "商品定价保存结果待核实，请重新读取")
			return
		}
		result, err := a.readProductPricingSettings(ctx, owner)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "设置已提交，但回读暂时失败；请重新读取")
			return
		}
		writeJSON(w, http.StatusOK, result)
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func normalizeProductPricingSettings(input *productPricingSettingsInput) {
	input.PackageFeeCNY = strings.TrimSpace(input.PackageFeeCNY)
	input.FXMode = strings.TrimSpace(input.FXMode)
	input.ManualFXRate = strings.TrimSpace(input.ManualFXRate)
	for i := range input.Tiers {
		input.Tiers[i].MinPurchaseCNY = strings.TrimSpace(input.Tiers[i].MinPurchaseCNY)
		input.Tiers[i].ProfitRatePercent = strings.TrimSpace(input.Tiers[i].ProfitRatePercent)
		if input.Tiers[i].MaxPurchaseCNY != nil {
			value := strings.TrimSpace(*input.Tiers[i].MaxPurchaseCNY)
			input.Tiers[i].MaxPurchaseCNY = &value
		}
	}
}

func validateProductPricingSettings(input productPricingSettingsInput) error {
	fee, ok := parseProductPricingNumber(input.PackageFeeCNY, productPricingMoneyPattern)
	if !ok || fee.Cmp(big.NewRat(1_000_000_000_000, 1)) >= 0 {
		return errors.New("全局打包费必须是 0 至 999999999999.9999 之间的 CNY 金额")
	}
	if input.FXMode != "auto" && input.FXMode != "manual" {
		return errors.New("汇率方式只能选择自动或手动")
	}
	if input.ManualFXRate != "" {
		rate, valid := parseProductPricingNumber(input.ManualFXRate, productPricingFXPattern)
		if !valid || rate.Sign() <= 0 || rate.Cmp(big.NewRat(10_000, 1)) >= 0 {
			return errors.New("手动汇率必须大于 0 且小于 10000，最多 6 位小数")
		}
	}
	if input.FXMode == "manual" && input.ManualFXRate == "" {
		return errors.New("选择手动汇率时必须填写有效汇率")
	}
	if len(input.Tiers) == 0 {
		return nil
	}

	var previousMax *big.Rat
	for i, tier := range input.Tiers {
		minimum, valid := parseProductPricingNumber(tier.MinPurchaseCNY, productPricingMoneyPattern)
		if !valid || minimum.Cmp(big.NewRat(1_000_000_000_000, 1)) >= 0 {
			return errors.New("每档采购价下限必须是有效的非负 CNY 金额")
		}
		if i == 0 && minimum.Sign() != 0 {
			return errors.New("第一档采购价下限必须从 0 开始")
		}
		profit, valid := parseProductPricingNumber(tier.ProfitRatePercent, productPricingRatePattern)
		if !valid || profit.Cmp(big.NewRat(100, 1)) >= 0 {
			return errors.New("每档利润率必须大于等于 0 且小于 100%")
		}
		if i > 0 && (previousMax == nil || previousMax.Cmp(minimum) != 0) {
			return errors.New("阶梯利润率必须连续、不重叠；上一档上限必须等于下一档下限")
		}
		if tier.MaxPurchaseCNY == nil {
			if i != len(input.Tiers)-1 {
				return errors.New("只有最后一档可以设置为无上限")
			}
			continue
		}
		maximum, valid := parseProductPricingNumber(*tier.MaxPurchaseCNY, productPricingMoneyPattern)
		if !valid || maximum.Cmp(minimum) <= 0 || maximum.Cmp(big.NewRat(1_000_000_000_000, 1)) >= 0 {
			return errors.New("每档上限必须大于下限，且为有效的 CNY 金额")
		}
		if i == len(input.Tiers)-1 {
			return errors.New("最后一档必须设置为无上限")
		}
		previousMax = maximum
	}
	return nil
}

func parseProductPricingNumber(value string, pattern *regexp.Regexp) (*big.Rat, bool) {
	if !pattern.MatchString(value) {
		return nil, false
	}
	number, ok := new(big.Rat).SetString(value)
	return number, ok
}

func (a collectionAPI) readProductPricingSettings(ctx context.Context, owner string) (productPricingSettingsResponse, error) {
	result := productPricingSettingsResponse{
		PackageFeeCNY: "0",
		FXMode:        "auto",
		Tiers:         []productPricingTier{},
		FX:            productPricingFX{Mode: "auto"},
	}
	var tiersJSON []byte
	err := a.store.DB.QueryRow(ctx, `
SELECT trim_scale(package_fee_cny)::text,
       fx_mode,
       COALESCE(trim_scale(manual_fx_rate)::text, ''),
       tiers,
       revision
FROM app.user_product_pricing_settings
WHERE owner_user_id = $1::uuid`, owner).Scan(
		&result.PackageFeeCNY, &result.FXMode, &result.ManualFXRate, &tiersJSON, &result.Revision,
	)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return productPricingSettingsResponse{}, err
	}
	if err == nil {
		if err := json.Unmarshal(tiersJSON, &result.Tiers); err != nil {
			return productPricingSettingsResponse{}, err
		}
	}
	if result.PackageFeeCNY == "" {
		result.PackageFeeCNY = "0"
	}
	result.PackageFeeCNY = trimProductPricingNumber(result.PackageFeeCNY)
	result.ManualFXRate = trimProductPricingNumber(result.ManualFXRate)
	if result.Tiers == nil {
		result.Tiers = []productPricingTier{}
	}
	result.FX.Mode = result.FXMode
	if result.FXMode == "manual" {
		if result.ManualFXRate != "" {
			result.FX = productPricingFX{Mode: "manual", Available: true, Rate: result.ManualFXRate, Source: "manual"}
		}
		return result, nil
	}

	var accountingDay, observationDay, rate, source string
	err = a.store.DB.QueryRow(ctx, `
SELECT accounting_day::text,
       observation_day::text,
       trim_scale(locked_rate)::text,
       source
FROM app.daily_usd_cny_rates
WHERE accounting_day = (now() AT TIME ZONE 'Asia/Shanghai')::date`).Scan(
		&accountingDay, &observationDay, &rate, &source,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return productPricingSettingsResponse{}, err
	}
	result.FX = productPricingFX{
		Mode: "auto", Available: true, Rate: trimProductPricingNumber(rate),
		Source: source, AccountingDay: accountingDay, ObservationDay: observationDay,
	}
	return result, nil
}

func trimProductPricingNumber(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.Contains(value, ".") {
		value = strings.TrimRight(value, "0")
		value = strings.TrimRight(value, ".")
	}
	if value == "" {
		return "0"
	}
	return value
}
