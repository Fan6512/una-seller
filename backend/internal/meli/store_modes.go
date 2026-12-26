package meli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Display metadata only; no mode here grants any business or publication permission.
const storeModeUnknown = "undetermined"

// Version 2 accepts only an explicitly verified additive mapping for display.
// Retry formerly failed/paused observations once under the corrected contract.
const storeModeEvidenceVersion = 2

type storeModeSite struct {
	SiteID                string `json:"site_id"`
	LogisticType          string `json:"logistic_type"`
	OfficialBusinessModel string `json:"official_business_model"`
	UserProduct           string `json:"user_product"`
}

type storeModeRecord struct {
	scopeKey     string
	version      int
	state        string
	attemptCount int
	leaseUntil   *time.Time
	retryAt      *time.Time
	checkedAt    *time.Time
	sitesJSON    []byte
}

// Fingerprint binds the evidence to the authenticated owner, store, seller and
// exact set of child IDs. It is independent of token rotation and row order.
func storeModeScope(owner, storeID, seller string, markets []Marketplace) string {
	if len(markets) == 0 || len(markets) > 32 {
		return ""
	}
	tuples := make([][3]string, 0, len(markets))
	seen := make(map[[2]string]bool, len(markets))
	for _, m := range markets {
		key := [2]string{m.SiteID, m.LogisticType}
		child := m.UserID.String()
		if m.SiteID == "" || m.LogisticType == "" || child == "" || child == "0" || seen[key] {
			return ""
		}
		seen[key] = true
		tuples = append(tuples, [3]string{m.SiteID, m.LogisticType, child})
	}
	sort.Slice(tuples, func(i, j int) bool {
		if tuples[i][0] != tuples[j][0] {
			return tuples[i][0] < tuples[j][0]
		}
		if tuples[i][1] != tuples[j][1] {
			return tuples[i][1] < tuples[j][1]
		}
		return tuples[i][2] < tuples[j][2]
	})
	data, _ := json.Marshal(struct {
		Identity [3]string
		Children [][3]string
	}{[3]string{strings.ToLower(owner), strings.ToLower(storeID), seller}, tuples})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func operationModeForBusinessModel(model, logistic string) string {
	switch model {
	case "CBT CN International Drop Shipping", "CBT US International Drop Shipping":
		if logistic == "remote" {
			return "self_shipping"
		}
	case "CBT CN Fulfillment":
		return "cn_fulfillment"
	case "CBT CN Fulfillment Managed":
		return "fully_managed"
	case "CBT Local Fulfillment":
		return "local_fulfillment"
	case "CBT US Fulfillment":
		return "us_fulfillment"
	case "CBT Local Cross Dock":
		return "cross_dock"
	}
	return storeModeUnknown
}

func listingModeForUserProduct(up string) string {
	switch up {
	case "enabled":
		return "up"
	case "disabled":
		return "legacy_candidate"
	default:
		return storeModeUnknown
	}
}

func aggregateStoreModes(modes []string) string {
	if len(modes) == 0 {
		return storeModeUnknown
	}
	result := modes[0]
	for _, mode := range modes {
		if mode == storeModeUnknown {
			return storeModeUnknown
		}
		if mode != result {
			result = "mixed"
		}
	}
	return result
}

// Only validated current account/mapping observations may supply these fields. A returned unknown or
// absent enum is a real observation, not evidence of a specific business type.
func validStoreModeSites(markets []Marketplace, sites []storeModeSite) bool {
	if len(markets) == 0 || len(markets) != len(sites) {
		return false
	}
	expected := make(map[[2]string]bool, len(markets))
	for _, m := range markets {
		key := [2]string{m.SiteID, m.LogisticType}
		if expected[key] {
			return false
		}
		expected[key] = true
	}
	for _, site := range sites {
		key := [2]string{site.SiteID, site.LogisticType}
		if !expected[key] {
			return false
		}
		delete(expected, key)
		model := site.OfficialBusinessModel
		if model != "unknown" && model != "unverified" && officialBusinessModel(model) != model {
			return false
		}
		if model == "" || (site.UserProduct != "enabled" && site.UserProduct != "disabled" && site.UserProduct != "unverified") {
			return false
		}
	}
	return len(expected) == 0
}

func applyStoreModes(store *Store, owner string, record storeModeRecord) {
	store.OperationMode, store.ListingMode = storeModeUnknown, storeModeUnknown
	store.OperationModeStatus = "unavailable"
	store.OperationModeCheckedAt, store.OperationModeRetryAt = nil, nil
	store.FTISubtype = "unknown"
	if store.Status != "connected" || store.MarketsStatus != "verified" {
		return
	}
	scope := storeModeScope(owner, store.ID, store.SellerID, store.Marketplaces)
	if scope == "" {
		return
	}
	store.OperationModeStatus = "pending"
	now := time.Now()
	// Even a superseded scope must not start a second in-flight attempt.
	if record.state == "verifying" && record.leaseUntil != nil && record.leaseUntil.After(now) {
		store.OperationModeStatus = "verifying"
		store.OperationModeRetryAt = record.leaseUntil
		return
	}
	// Version 1 verified the exact same historical scope, and its valid
	// display evidence remains truthful. Only unsuccessful old attempts
	// receive a new retry budget from the corrected version.
	if record.scopeKey != scope || (record.version != storeModeEvidenceVersion &&
		!(record.version == 1 && record.state == "verified")) {
		return
	}
	// A crashed fifth attempt also exhausts the budget after lease expiry.
	if record.state == "paused" || (record.state == "verifying" && record.attemptCount >= 5) {
		store.OperationModeStatus = "paused"
		return
	}
	if record.state == "failed" && record.retryAt != nil && record.retryAt.After(now) {
		store.OperationModeStatus = "failed"
		store.OperationModeRetryAt = record.retryAt
		return
	}
	if record.state != "verified" || record.checkedAt == nil || record.checkedAt.IsZero() || record.checkedAt.After(now) {
		return
	}
	var sites []storeModeSite
	if json.Unmarshal(record.sitesJSON, &sites) != nil || !validStoreModeSites(store.Marketplaces, sites) {
		return
	}
	operation := make([]string, 0, len(sites))
	listing := make([]string, 0, len(sites))
	for _, site := range sites {
		operation = append(operation, operationModeForBusinessModel(site.OfficialBusinessModel, site.LogisticType))
		listing = append(listing, listingModeForUserProduct(site.UserProduct))
	}
	store.OperationMode = aggregateStoreModes(operation)
	store.ListingMode = aggregateStoreModes(listing)
	store.OperationModeStatus = "verified"
	store.OperationModeCheckedAt = record.checkedAt
}
