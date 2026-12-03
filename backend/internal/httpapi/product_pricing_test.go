package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestValidateProductPricingSettings(t *testing.T) {
	valid := productPricingSettingsInput{
		PackageFeeCNY: "2.00",
		FXMode:        "auto",
		Tiers: []productPricingTier{
			{MinPurchaseCNY: "0", MaxPurchaseCNY: pricingStringPointer("100"), ProfitRatePercent: "20"},
			{MinPurchaseCNY: "100", MaxPurchaseCNY: pricingStringPointer("300"), ProfitRatePercent: "25"},
			{MinPurchaseCNY: "300", ProfitRatePercent: "30"},
		},
	}
	if err := validateProductPricingSettings(valid); err != nil {
		t.Fatalf("valid continuous tiers rejected: %v", err)
	}

	tests := []struct {
		name  string
		input productPricingSettingsInput
	}{
		{name: "first tier must start at zero", input: productPricingSettingsInput{
			PackageFeeCNY: "0", FXMode: "auto",
			Tiers: []productPricingTier{{MinPurchaseCNY: "1", ProfitRatePercent: "20"}},
		}},
		{name: "gap", input: productPricingSettingsInput{
			PackageFeeCNY: "0", FXMode: "auto",
			Tiers: []productPricingTier{
				{MinPurchaseCNY: "0", MaxPurchaseCNY: pricingStringPointer("100"), ProfitRatePercent: "20"},
				{MinPurchaseCNY: "101", ProfitRatePercent: "25"},
			},
		}},
		{name: "overlap", input: productPricingSettingsInput{
			PackageFeeCNY: "0", FXMode: "auto",
			Tiers: []productPricingTier{
				{MinPurchaseCNY: "0", MaxPurchaseCNY: pricingStringPointer("101"), ProfitRatePercent: "20"},
				{MinPurchaseCNY: "100", ProfitRatePercent: "25"},
			},
		}},
		{name: "last tier must be unbounded", input: productPricingSettingsInput{
			PackageFeeCNY: "0", FXMode: "auto",
			Tiers: []productPricingTier{{MinPurchaseCNY: "0", MaxPurchaseCNY: pricingStringPointer("100"), ProfitRatePercent: "20"}},
		}},
		{name: "profit rate below 100 percent", input: productPricingSettingsInput{
			PackageFeeCNY: "0", FXMode: "auto",
			Tiers: []productPricingTier{{MinPurchaseCNY: "0", ProfitRatePercent: "100"}},
		}},
		{name: "manual rate required", input: productPricingSettingsInput{
			PackageFeeCNY: "0", FXMode: "manual",
		}},
		{name: "zero manual rate rejected", input: productPricingSettingsInput{
			PackageFeeCNY: "0", FXMode: "manual", ManualFXRate: "0",
		}},
		{name: "negative package fee rejected", input: productPricingSettingsInput{
			PackageFeeCNY: "-1", FXMode: "auto",
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := validateProductPricingSettings(test.input); err == nil {
				t.Fatal("invalid product pricing settings accepted")
			}
		})
	}
}

func pricingStringPointer(value string) *string { return &value }

func TestTrimProductPricingNumber(t *testing.T) {
	cases := map[string]string{
		"100":      "100",
		"100.0000": "100",
		"6.6000":   "6.6",
		"0.0000":   "0",
		"0":        "0",
	}
	for input, expected := range cases {
		if actual := trimProductPricingNumber(input); actual != expected {
			t.Errorf("trimProductPricingNumber(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestProductPricingSettingsHTTPIsOwnerScopedAndRevisioned(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is required in CI")
		}
		t.Skip("TEST_DATABASE_URL is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	store, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal(err)
	}

	const owner = "7e880000-0000-4000-8000-000000000159"
	const otherOwner = "7e880000-0000-4000-8000-000000000160"
	cleanup := func() {
		_, _ = store.DB.Exec(context.Background(), `DELETE FROM app.user_product_pricing_settings WHERE owner_user_id IN ($1::uuid, $2::uuid)`, owner, otherOwner)
		_, _ = store.DB.Exec(context.Background(), `DELETE FROM app.user_service_credentials WHERE owner_user_id IN ($1::uuid, $2::uuid)`, owner, otherOwner)
		_, _ = store.DB.Exec(context.Background(), `DELETE FROM app.users WHERE id IN ($1::uuid, $2::uuid)`, owner, otherOwner)
	}
	cleanup()
	defer cleanup()

	call := func(user, method, body string) *httptest.ResponseRecorder {
		handler := HandlerWithCollections(store, stubVerifier{id: user})
		request := httptest.NewRequest(method, "/api/v1/account/product-pricing", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer test-session")
		request.Header.Set("Origin", "tauri://localhost")
		if method == http.MethodPut {
			request.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}

	initial := call(owner, http.MethodGet, "")
	if initial.Code != http.StatusOK {
		t.Fatalf("default GET status=%d body=%s", initial.Code, initial.Body.String())
	}
	var defaultSettings productPricingSettingsResponse
	if err := json.Unmarshal(initial.Body.Bytes(), &defaultSettings); err != nil {
		t.Fatal(err)
	}
	if defaultSettings.Revision != 0 || defaultSettings.PackageFeeCNY != "0" || defaultSettings.FXMode != "auto" || len(defaultSettings.Tiers) != 0 {
		t.Fatalf("unexpected defaults: %+v", defaultSettings)
	}

	body := `{"revision":0,"package_fee_cny":"2.00","fx_mode":"auto","manual_fx_rate":"","tiers":[{"min_purchase_cny":"0","max_purchase_cny":"100","profit_rate_percent":"20"},{"min_purchase_cny":"100","profit_rate_percent":"25"}]}`
	saved := call(owner, http.MethodPut, body)
	if saved.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", saved.Code, saved.Body.String())
	}
	var updated productPricingSettingsResponse
	if err := json.Unmarshal(saved.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Revision != 1 || updated.PackageFeeCNY != "2" || len(updated.Tiers) != 2 {
		t.Fatalf("unexpected saved settings: %+v", updated)
	}

	stale := call(owner, http.MethodPut, body)
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale revision status=%d body=%s", stale.Code, stale.Body.String())
	}
	other := call(otherOwner, http.MethodGet, "")
	if other.Code != http.StatusOK {
		t.Fatalf("other owner GET status=%d body=%s", other.Code, other.Body.String())
	}
	var otherSettings productPricingSettingsResponse
	if err := json.Unmarshal(other.Body.Bytes(), &otherSettings); err != nil {
		t.Fatal(err)
	}
	if otherSettings.Revision != 0 || otherSettings.PackageFeeCNY != "0" || len(otherSettings.Tiers) != 0 {
		t.Fatalf("settings leaked across owners: %+v", otherSettings)
	}
}
