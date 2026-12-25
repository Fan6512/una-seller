package meli

import (
	"encoding/json"
	"testing"
	"time"
)

func TestStoreModesIndependentCurrentScope(t *testing.T) {
	for _, tc := range []struct {
		model, logistics, flag, operation, listing string
	}{
		{"CBT CN International Drop Shipping", "remote", "enabled", "self_shipping", "up"},
		{"CBT US International Drop Shipping", "remote", "disabled", "self_shipping", "legacy_candidate"},
		{"CBT CN International Drop Shipping", "fulfillment", "enabled", "undetermined", "up"},
		{"CBT CN Fulfillment", "fulfillment", "enabled", "cn_fulfillment", "up"},
		{"CBT CN Fulfillment Managed", "fulfillment", "unverified", "fully_managed", "undetermined"},
		{"CBT Local Fulfillment", "fulfillment", "enabled", "local_fulfillment", "up"},
		{"CBT US Fulfillment", "fulfillment", "enabled", "us_fulfillment", "up"},
		{"CBT Local Cross Dock", "cross_docking", "enabled", "cross_dock", "up"},
		{"unknown", "remote", "enabled", "undetermined", "up"},
		{"unverified", "remote", "unverified", "undetermined", "undetermined"},
	} {
		t.Run(tc.model+"/"+tc.flag, func(t *testing.T) {
			st := Store{ID: "store", SellerID: "123", Status: "connected", MarketsStatus: "verified", PublicationMode: "undetermined",
				Marketplaces: []Marketplace{{UserID: json.Number("456"), SiteID: "MLM", LogisticType: tc.logistics}}}
			now := time.Now().Add(-time.Second)
			sites, _ := json.Marshal([]storeModeSite{{"MLM", tc.logistics, tc.model, tc.flag}})
			record := storeModeRecord{scopeKey: storeModeScope("owner", st.ID, st.SellerID, st.Marketplaces),
				version: storeModeEvidenceVersion, state: "verified", checkedAt: &now, sitesJSON: sites}
			applyStoreModes(&st, "owner", record)
			if st.OperationMode != tc.operation || st.ListingMode != tc.listing || st.OperationModeStatus != "verified" ||
				st.FTISubtype != "unknown" || st.PublicationMode != "undetermined" {
				t.Fatalf("unexpected independent modes: %+v", st)
			}
			st.Marketplaces[0].UserID = json.Number("789")
			applyStoreModes(&st, "owner", record)
			if st.OperationModeStatus != "pending" || st.OperationMode != storeModeUnknown || st.ListingMode != storeModeUnknown {
				t.Fatal("same-count changed child identity retained stale evidence")
			}
		})
	}
}

func TestStoreModeScopeAndAggregate(t *testing.T) {
	markets := []Marketplace{
		{UserID: json.Number("1"), SiteID: "MLM", LogisticType: "remote"},
		{UserID: json.Number("2"), SiteID: "MLB", LogisticType: "remote"},
	}
	scope := storeModeScope("owner", "store", "parent", markets)
	markets[0], markets[1] = markets[1], markets[0]
	if scope != storeModeScope("owner", "store", "parent", markets) ||
		scope == storeModeScope("other", "store", "parent", markets) ||
		scope == storeModeScope("owner", "other", "parent", markets) ||
		scope == storeModeScope("owner", "store", "other", markets) {
		t.Fatal("scope did not bind the complete identity independently of ordering")
	}
	cn := operationModeForBusinessModel("CBT CN International Drop Shipping", "remote")
	us := operationModeForBusinessModel("CBT US International Drop Shipping", "remote")
	if aggregateStoreModes([]string{cn, us}) != "self_shipping" ||
		aggregateStoreModes([]string{cn, "fully_managed"}) != "mixed" ||
		aggregateStoreModes([]string{cn, storeModeUnknown}) != storeModeUnknown {
		t.Fatal("operation group aggregation drifted")
	}
	if validStoreModeSites(markets, []storeModeSite{{"MLM", "remote", "unknown", "enabled"}, {"MLM", "remote", "unknown", "enabled"}}) {
		t.Fatal("duplicate evidence matched current scope")
	}
}

func TestStoreModeVersionAndFailure(t *testing.T) {
	now := time.Now().Add(-time.Second)
	retry := time.Now().Add(time.Minute)
	st := Store{ID: "store", SellerID: "123", Status: "connected", MarketsStatus: "verified",
		Marketplaces: []Marketplace{{UserID: json.Number("456"), SiteID: "MLM", LogisticType: "remote"}}}
	scope := storeModeScope("owner", st.ID, st.SellerID, st.Marketplaces)
	record := storeModeRecord{scopeKey: scope, version: storeModeEvidenceVersion + 1, state: "verified", checkedAt: &now}
	applyStoreModes(&st, "owner", record)
	if st.OperationModeStatus != "pending" {
		t.Fatal("wrong version accepted")
	}
	record.version, record.state, record.retryAt = storeModeEvidenceVersion, "failed", &retry
	applyStoreModes(&st, "owner", record)
	if st.OperationModeStatus != "failed" || st.OperationMode != storeModeUnknown {
		t.Fatal("failed attempt manufactured a known mode")
	}
	record.state, record.attemptCount = "paused", 5
	applyStoreModes(&st, "owner", record)
	if st.OperationModeStatus != "paused" || st.OperationModeRetryAt != nil {
		t.Fatal("paused attempts became retryable")
	}
	record.state, record.leaseUntil = "verifying", &now
	applyStoreModes(&st, "owner", record)
	if st.OperationModeStatus != "paused" {
		t.Fatal("expired final attempt did not exhaust retry budget")
	}
	st.Status = "disconnected"
	applyStoreModes(&st, "owner", record)
	if st.OperationModeStatus != "unavailable" {
		t.Fatal("disconnected store retained a current mode")
	}
}

func TestVerifiedVersionOneStoreModeEvidenceIsRetained(t *testing.T) {
	now := time.Now().Add(-time.Second)
	retry := time.Now().Add(time.Minute)
	st := Store{ID: "store", SellerID: "123", Status: "connected", MarketsStatus: "verified",
		Marketplaces: []Marketplace{{UserID: "456", SiteID: "MLM", LogisticType: "remote"}}}
	scope := storeModeScope("owner", st.ID, st.SellerID, st.Marketplaces)
	sites, _ := json.Marshal([]storeModeSite{{"MLM", "remote", "CBT CN International Drop Shipping", "enabled"}})
	record := storeModeRecord{scopeKey: scope, version: 1, state: "verified", checkedAt: &now, sitesJSON: sites}
	applyStoreModes(&st, "owner", record)
	if st.OperationModeStatus != "verified" || st.OperationMode != "self_shipping" || st.ListingMode != "up" {
		t.Fatal("valid version-one evidence unnecessarily invalidated")
	}
	st.Marketplaces[0].UserID = "789"
	applyStoreModes(&st, "owner", record)
	if st.OperationModeStatus != "pending" || st.OperationMode != storeModeUnknown {
		t.Fatal("changed child retained historical evidence")
	}
	st.Marketplaces[0].UserID = "456"
	record.sitesJSON = []byte(`[{"site_id":"MPE","logistic_type":"remote","official_business_model":"unknown","user_product":"enabled"}]`)
	applyStoreModes(&st, "owner", record)
	if st.OperationModeStatus != "pending" {
		t.Fatal("invalid version-one evidence retained")
	}
	record.sitesJSON = sites
	for _, state := range []string{"failed", "paused", "verifying"} {
		record.state, record.attemptCount, record.retryAt, record.leaseUntil = state, 5, &retry, &now
		applyStoreModes(&st, "owner", record)
		if st.OperationModeStatus != "pending" {
			t.Fatalf("version-one %s did not get new retry admission", state)
		}
	}
	record.leaseUntil = &retry
	applyStoreModes(&st, "owner", record)
	if st.OperationModeStatus != "verifying" {
		t.Fatal("live old lease did not block overlapping retry")
	}
}
