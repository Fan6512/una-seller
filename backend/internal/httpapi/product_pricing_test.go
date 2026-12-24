package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestProductPricingDraftSnapshotCASAndFinanceIsolation(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing")
		}
		t.Skip("requires disposable PG17")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	store, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err = migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal(err)
	}
	const owner = "7e880000-0000-4000-8000-000000000161"
	const storeID = "7e880000-0000-4000-8000-000000000162"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := store.DB.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	defer func() {
		store.DB.Exec(context.Background(), `DROP TRIGGER IF EXISTS pr160_snapshot_failure ON app.own_products`)
		store.DB.Exec(context.Background(), `DROP FUNCTION IF EXISTS app.pr160_snapshot_failure()`)
		store.DB.Exec(context.Background(), `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, owner)
		store.DB.Exec(context.Background(), `DELETE FROM app.source_products WHERE owner_user_id=$1::uuid`, owner)
		store.DB.Exec(context.Background(), `DELETE FROM app.meli_store_connections WHERE id=$1::uuid`, storeID)
		store.DB.Exec(context.Background(), `DELETE FROM app.users WHERE id=$1::uuid`, owner)
	}()
	exec(`INSERT INTO app.users(id) VALUES($1::uuid)`, owner)
	exec(`INSERT INTO app.meli_store_connections(id,owner_user_id,seller_id,status) VALUES($1::uuid,$2::uuid,'pr160-fin-isolation','disconnected')`, storeID, owner)
	exec(`INSERT INTO app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,packing_cost_cny)
		VALUES($1::uuid,'MLM','remote','161','1231601','paid','USD',20,now(),now(),2)`, storeID)
	exec(`INSERT INTO app.meli_order_purchases(store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny)
		VALUES($1::uuid,'MLM','remote','161','1231601','123456789',30)`, storeID)
	finance := func() string {
		t.Helper()
		var v string
		e := store.DB.QueryRow(ctx, `SELECT jsonb_build_array(
		(SELECT jsonb_agg(to_jsonb(o)) FROM app.meli_orders o WHERE store_id=$1::uuid),
		(SELECT jsonb_agg(to_jsonb(p)) FROM app.meli_order_purchases p WHERE store_id=$1::uuid),
		(SELECT jsonb_agg(to_jsonb(f) ORDER BY accounting_day) FROM app.daily_usd_cny_rates f))::text`, storeID).Scan(&v)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	before := finance()
	settings := func(rev int, fee string) {
		t.Helper()
		body := `{"revision":` + fmt.Sprint(rev) + `,"package_fee_cny":"` + fee + `","fx_mode":"manual","manual_fx_rate":"7","tiers":[{"min_purchase_cny":"0","max_purchase_cny":"100","profit_rate_percent":"20"},{"min_purchase_cny":"100","profit_rate_percent":"30"}]}`
		r := httptest.NewRequest(http.MethodPut, "/api/v1/account/product-pricing", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer fixture")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		HandlerWithCollections(store, stubVerifier{id: owner}).ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("settings %d %s", w.Code, w.Body.String())
		}
	}
	settings(0, "2")
	newSource := func(asin string) string {
		t.Helper()
		in := collections.Input{Platform: "amazon", Site: "US", SourceURL: "https://www.amazon.com/dp/" + asin, Status: "complete", Title: collections.Field[string]{Present: true, Value: "Pricing fixture"}}
		v, _, e := store.Save(ctx, owner, in)
		if e != nil {
			t.Fatal(e)
		}
		return v.ID
	}
	fields := collections.ListingFields{PurchasePrice: "10", PurchaseCurrency: "CNY", Pricing: &collections.ProductPricingState{Mode: "auto"}, VariantIdentityVersion: 1, Variants: &[]collections.ListingVariant{
		{SellerSKU: "A", Attributes: map[string]string{"Color": "Black"}, Pricing: &collections.ProductPricingState{Mode: "auto"}},
		{SellerSKU: "B", Attributes: map[string]string{"Color": "White"}, PurchaseCostCNY: new("100"), Pricing: &collections.ProductPricingState{Mode: "auto"}},
		{SellerSKU: "C", Attributes: map[string]string{"Color": "Red"}, TargetNetProceedsUSD: new("88"), Pricing: &collections.ProductPricingState{Mode: "manual"}},
	}}
	id := newSource("B000000161")
	in := collections.WorkingDraftInput{Title: "Pricing fixture", ListingFields: &fields}
	draft, err := store.SaveWorkingDraft(ctx, owner, id, in)
	if err != nil {
		t.Fatal(err)
	}
	if *draft.ListingFields.TargetNetProceedsUSD != "2.0571" || *(*draft.ListingFields.Variants)[1].TargetNetProceedsUSD != "18.9429" {
		t.Fatalf("wrong initial pricing %+v", draft)
	}
	settings(1, "9")
	fresh, err := store.GetWorkingDraft(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Revision != draft.Revision || *fresh.ListingFields.TargetNetProceedsUSD != "3.2571" || *(*fresh.ListingFields.Variants)[2].TargetNetProceedsUSD != "88" {
		t.Fatal("read refresh changed CAS/manual or failed automatic refresh")
	}
	// Missing inputs must persist JSON null, not resurrect the old target via the JSONB merge.
	fresh.ListingFields.PurchasePrice = ""
	in.ExpectedRevision = fresh.Revision
	in.ListingFields = &fresh.ListingFields
	missing, e := store.SaveWorkingDraft(ctx, owner, id, in)
	if e != nil {
		t.Fatal(e)
	}
	var cleared bool
	if e = store.DB.QueryRow(ctx, `SELECT listing_fields->'target_net_proceeds_usd'='null'::jsonb FROM app.collection_working_drafts WHERE source_product_id=$1::uuid`, id).Scan(&cleared); e != nil || !cleared || missing.ListingFields.TargetNetProceedsUSD != nil || missing.ListingFields.Pricing.Reason != "purchase_missing" {
		t.Fatal("missing purchase retained stale target")
	}
	missing.ListingFields.PurchasePrice = "10"
	in.ExpectedRevision = missing.Revision
	in.ListingFields = &missing.ListingFields
	restoredCost, e := store.SaveWorkingDraft(ctx, owner, id, in)
	if e != nil {
		t.Fatal(e)
	}
	fresh = &restoredCost
	// An explicit product manual target does not override a SKU's inherited purchase cost.
	fresh.ListingFields.TargetNetProceedsUSD = new("77")
	fresh.ListingFields.Pricing = &collections.ProductPricingState{Mode: "manual"}
	in.ExpectedRevision = fresh.Revision
	in.ListingFields = &fresh.ListingFields
	draft, err = store.SaveWorkingDraft(ctx, owner, id, in)
	if err != nil {
		t.Fatal(err)
	}
	if *(*draft.ListingFields.Variants)[0].TargetNetProceedsUSD == "77" {
		t.Fatal("SKU inherited product manual target")
	}
	settings(2, "16")
	fresh, err = store.GetWorkingDraft(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if *fresh.ListingFields.TargetNetProceedsUSD != "77" || *(*fresh.ListingFields.Variants)[2].TargetNetProceedsUSD != "88" {
		t.Fatal("settings overwrote manual values")
	}
	// The product and one SKU restore independently, server discards forged metadata.
	fresh.ListingFields.Pricing = &collections.ProductPricingState{Mode: "auto", RestoreAuto: true, Basis: &collections.ProductPricingBasis{AlgorithmVersion: 999}}
	(*fresh.ListingFields.Variants)[2].Pricing = &collections.ProductPricingState{Mode: "auto", RestoreAuto: true}
	in.ExpectedRevision = fresh.Revision
	in.ListingFields = &fresh.ListingFields
	draft, err = store.SaveWorkingDraft(ctx, owner, id, in)
	if err != nil {
		t.Fatal(err)
	}
	if draft.ListingFields.Pricing.Mode != "auto" || draft.ListingFields.Pricing.RestoreAuto || draft.ListingFields.Pricing.Basis.AlgorithmVersion != 1 || (*draft.ListingFields.Variants)[2].Pricing.Mode != "auto" {
		t.Fatal("restore failed")
	}
	// Two real writers race on the same revision: exactly one may commit.
	in.ExpectedRevision = draft.Revision
	in.ListingFields = &draft.ListingFields
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; _, e := store.SaveWorkingDraft(ctx, owner, id, in); results <- e }()
	}
	close(start)
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for e := range results {
		if e == nil {
			success++
		} else if errors.Is(e, collections.ErrDraftConflict) {
			conflict++
		} else {
			t.Fatal(e)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal("CAS lost update")
	}
	fresh, err = store.GetWorkingDraft(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	// Force failure at the insertion boundary: no partial product or draft mutation.
	exec(`CREATE FUNCTION app.pr160_snapshot_failure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.owner_user_id='7e880000-0000-4000-8000-000000000161'::uuid THEN RAISE EXCEPTION 'pr160 forced failure'; END IF; RETURN NEW; END $$`)
	exec(`CREATE TRIGGER pr160_snapshot_failure BEFORE INSERT ON app.own_products FOR EACH ROW EXECUTE FUNCTION app.pr160_snapshot_failure()`)
	if _, _, e := store.Promote(ctx, owner, id, fresh.Revision); e == nil {
		t.Fatal("forced insert succeeded")
	}
	var count int
	store.DB.QueryRow(ctx, `SELECT count(*) FROM app.own_products WHERE source_product_id=$1::uuid`, id).Scan(&count)
	if count != 0 {
		t.Fatal("partial promotion")
	}
	afterFailure, e := store.GetWorkingDraft(ctx, owner, id)
	if e != nil || afterFailure.Revision != fresh.Revision {
		t.Fatal("failed transaction changed draft")
	}
	exec(`DROP TRIGGER pr160_snapshot_failure ON app.own_products`)
	exec(`DROP FUNCTION app.pr160_snapshot_failure()`)
	product, created, err := store.Promote(ctx, owner, id, fresh.Revision)
	if err != nil || !created {
		t.Fatalf("promote %v", err)
	}
	snapshot, _ := json.Marshal(product.ListingFields)
	for _, v := range *product.ListingFields.Variants {
		if v.Pricing == nil || v.Pricing.Basis == nil || v.Pricing.Basis.PackingFeeUnit != "per_package" || v.Pricing.Basis.SettingsRevision != 3 || v.Pricing.Basis.CalculatedAt.IsZero() {
			t.Fatal("incomplete SKU snapshot")
		}
	}
	settings(3, "23")
	product, err = store.GetOwnProduct(ctx, owner, product.ID)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := json.Marshal(product.ListingFields)
	if string(current) != string(snapshot) {
		t.Fatal("settings changed product snapshot")
	}
	converted, err := store.GetWorkingDraft(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if converted.ListingFields.Pricing.Basis.SettingsRevision != 3 {
		t.Fatal("converted draft refreshed")
	}
	if _, e := store.SaveWorkingDraft(ctx, owner, id, in); !errors.Is(e, collections.ErrDraftConverted) && !errors.Is(e, collections.ErrDraftConflict) {
		t.Fatalf("converted save %v", e)
	}
	edit := collections.OwnProductEdit{Title: "Edited fixture", ListingFields: &product.ListingFields, ExpectedRevision: product.Revision}
	edit.ListingFields.PurchasePrice = "25"
	edited, e := store.UpdateOwnProduct(ctx, owner, product.ID, edit)
	if e != nil {
		t.Fatal(e)
	}
	if *edited.ListingFields.TargetNetProceedsUSD != *product.ListingFields.TargetNetProceedsUSD || edited.ListingFields.Pricing.Basis.SettingsRevision != 3 {
		t.Fatal("ordinary edit rewrote snapshot")
	}
	if _, e = store.UpdateOwnProduct(ctx, owner, product.ID, edit); !errors.Is(e, collections.ErrDraftConflict) {
		t.Fatal("product CAS not enforced")
	}
	edited.ListingFields.Pricing = &collections.ProductPricingState{Mode: "auto", RestoreAuto: true}
	edit.ExpectedRevision = edited.Revision
	edit.ListingFields = &edited.ListingFields
	edited, e = store.UpdateOwnProduct(ctx, owner, product.ID, edit)
	if e != nil {
		t.Fatal(e)
	}
	if edited.ListingFields.Pricing.Basis.SettingsRevision != 4 || *edited.ListingFields.TargetNetProceedsUSD != "8.2286" {
		t.Fatal("product restore did not use latest effective inputs")
	}
	for _, v := range *edited.ListingFields.Variants {
		if v.Pricing.Basis.SettingsRevision != 3 {
			t.Fatal("product restore changed SKU snapshot")
		}
	}
	// Unknown ownership and idempotent retry cannot rewrite the accepted product.
	if _, e = store.GetWorkingDraft(ctx, "7e880000-0000-4000-8000-000000000163", id); !errors.Is(e, collections.ErrNotFound) {
		t.Fatal("owner leak")
	}
	if again, created, e := store.Promote(ctx, owner, id, 0); e != nil || created || again.Revision != edited.Revision {
		t.Fatal("promotion retry rewrote product")
	}
	// A save and promotion race on the same source/revision. Either serial outcome is valid.
	raceID := newSource("B000000164")
	raceDraft, e := store.SaveWorkingDraft(ctx, owner, raceID, collections.WorkingDraftInput{Title: "Before race", ListingFields: &fields})
	if e != nil {
		t.Fatal(e)
	}
	raceStart := make(chan struct{})
	raceSave := make(chan error, 1)
	racePromote := make(chan error, 1)
	go func() {
		<-raceStart
		_, err := store.SaveWorkingDraft(ctx, owner, raceID, collections.WorkingDraftInput{Title: "After race", ListingFields: &raceDraft.ListingFields, ExpectedRevision: raceDraft.Revision})
		raceSave <- err
	}()
	go func() {
		<-raceStart
		_, _, err := store.Promote(ctx, owner, raceID, raceDraft.Revision)
		racePromote <- err
	}()
	close(raceStart)
	saveErr, promoteErr := <-raceSave, <-racePromote
	if promoteErr == nil {
		if !errors.Is(saveErr, collections.ErrDraftConverted) && !errors.Is(saveErr, collections.ErrDraftConflict) {
			t.Fatalf("save after promotion: %v", saveErr)
		}
	} else {
		if !errors.Is(promoteErr, collections.ErrDraftConflict) || saveErr != nil {
			t.Fatalf("race save=%v promote=%v", saveErr, promoteErr)
		}
		latest, err := store.GetWorkingDraft(ctx, owner, raceID)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = store.Promote(ctx, owner, raceID, latest.Revision); err != nil {
			t.Fatal(err)
		}
	}
	if finance() != before {
		t.Fatal("product pricing mutated FIN order/purchase/rate evidence")
	}
}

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

	// Inspect every pool session together, matching session defaults before/after.
	captureTimeouts := func() string {
		held := []func(){}
		defer func() {
			for _, release := range held {
				release()
			}
		}()
		var values []string
		for range store.DB.Stat().MaxConns() {
			c, e := store.DB.Acquire(ctx)
			if e != nil {
				t.Fatal(e)
			}
			held = append(held, c.Release)
			var lock, statement string
			if e = c.QueryRow(ctx, `SELECT current_setting('lock_timeout'),current_setting('statement_timeout')`).Scan(&lock, &statement); e != nil {
				t.Fatal(e)
			}
			values = append(values, lock+"|"+statement)
		}
		sort.Strings(values)
		return strings.Join(values, ",")
	}
	before := captureTimeouts()
	// A separate session holds the exact owner row. The pre-COMMIT
	// SQL budget must fail locally without changing revision or billing facts.
	blocker, err := store.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = blocker.Exec(ctx, `SELECT 1 FROM app.user_product_pricing_settings WHERE owner_user_id=$1::uuid FOR UPDATE`, owner); err != nil {
		blocker.Rollback(ctx)
		t.Fatal(err)
	}
	start := time.Now()
	busy := call(owner, http.MethodPut, strings.Replace(body, `"revision":0`, `"revision":1`, 1))
	elapsed := time.Since(start)
	if err = blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if busy.Code != http.StatusInternalServerError || elapsed >= 5*time.Second {
		t.Fatalf("pricing CAS lock wait not bounded: HTTP%d", busy.Code)
	}
	unchanged := call(owner, http.MethodGet, "")
	var observed productPricingSettingsResponse
	if json.Unmarshal(unchanged.Body.Bytes(), &observed) != nil || observed.Revision != 1 {
		t.Fatal("blocked CAS altered revision")
	}
	if after := captureTimeouts(); after != before {
		t.Fatal("transaction-local timeout leaked into session")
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
