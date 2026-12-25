package meli

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"time"
)

type StorePerformance struct {
	Items               []StorePerformanceSite `json:"items"`
	ReputationCheckedAt *time.Time             `json:"reputation_checked_at"`
	CapacityCheckedAt   *time.Time             `json:"capacity_checked_at"`
}

type StorePerformanceSite struct {
	Site       string                `json:"site_id"`
	Logistic   string                `json:"logistic_type"`
	Reputation *StoreReputation      `json:"reputation"`
	Capacity   *StoreListingCapacity `json:"capacity"`
}

type StoreListingCapacity struct {
	Quota     int64  `json:"quota"`
	Used      int64  `json:"used"`
	Remaining *int64 `json:"remaining"`
}

type StoreReputation struct {
	Level        string                      `json:"level_id"`
	PowerSeller  string                      `json:"power_seller_status"`
	Protected    bool                        `json:"protected"`
	Transactions StoreReputationTransactions `json:"transactions"`
	Metrics      StoreReputationMetrics      `json:"metrics"`
}

type StoreReputationTransactions struct {
	Period    string `json:"period"`
	Total     *int64 `json:"total"`
	Completed *int64 `json:"completed"`
	Canceled  *int64 `json:"canceled"`
}

type StoreReputationMetrics struct {
	Sales         StoreReputationSales `json:"sales"`
	Claims        StoreReputationRate  `json:"claims"`
	Delayed       StoreReputationRate  `json:"delayed_handling_time"`
	Cancellations StoreReputationRate  `json:"cancellations"`
}

type StoreReputationSales struct {
	Period    string `json:"period"`
	Completed *int64 `json:"completed"`
}

type StoreReputationRate struct {
	Period string   `json:"period"`
	Rate   *float64 `json:"rate"`
	Value  *int64   `json:"value"`
}

type reputationResponse struct {
	UserID json.Number `json:"user_id"`
	Site   string      `json:"site_id"`
	Items  []struct {
		Marketplace
		Reputation *struct {
			StoreReputation
			Excluded          json.RawMessage `json:"excluded"`
			ProtectionEndDate *string         `json:"protection_end_date"`
			RealLevel         *string         `json:"real_level"`
		} `json:"seller_reputation"`
	} `json:"seller_reputation"`
}

func boundedPeriod(period string) string {
	if len(period) > 32 || strings.TrimSpace(period) != period {
		return ""
	}
	return period
}

func nonnegativeCount(count *int64) *int64 {
	if count == nil || *count < 0 {
		return nil
	}
	return count
}

func normalizeReputationRate(metric StoreReputationRate) StoreReputationRate {
	metric.Period = boundedPeriod(metric.Period)
	metric.Value = nonnegativeCount(metric.Value)
	if metric.Rate != nil && (math.IsNaN(*metric.Rate) || math.IsInf(*metric.Rate, 0) || *metric.Rate < 0 || *metric.Rate > 1) {
		metric.Rate = nil
	}
	return metric
}

// The official protection-only fields must have valid values. Excluded may be
// returned as an empty placeholder; only a structure with actual data is evidence.
func hasReputationProtection(realLevel, endDate *string, excluded json.RawMessage) bool {
	if realLevel != nil {
		switch *realLevel {
		case "1_red", "2_orange", "3_yellow", "4_light_green", "5_green":
			return true
		}
	}
	if endDate != nil {
		for _, layout := range []string{time.RFC3339, time.DateOnly} {
			if parsed, err := time.Parse(layout, *endDate); err == nil && !parsed.IsZero() {
				return true
			}
		}
	}
	var value any
	if json.Unmarshal(excluded, &value) != nil {
		return false
	}
	switch value.(type) {
	case map[string]any, []any:
		return hasExcludedReputationData(value)
	default:
		return false
	}
}

func hasExcludedReputationData(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for _, entry := range value {
			if hasExcludedReputationData(entry) {
				return true
			}
		}
	case []any:
		for _, entry := range value {
			if hasExcludedReputationData(entry) {
				return true
			}
		}
	case float64:
		return true // A documented metric can legitimately equal zero.
	case string:
		return strings.TrimSpace(value) != ""
	}
	return false
}

func reputationFor(response reputationResponse, market Marketplace) *StoreReputation {
	var result *StoreReputation
	matches := 0
	for _, row := range response.Items {
		if row.SiteID != market.SiteID || row.LogisticType != market.LogisticType || row.UserID.String() != market.UserID.String() {
			continue
		}
		matches++
		if row.Reputation == nil {
			continue
		}
		r := row.Reputation.StoreReputation
		// Do not show arbitrary upstream labels or infer a grade from metrics.
		switch r.Level {
		case "1_red", "2_orange", "3_yellow", "4_light_green", "5_green":
		default:
			r.Level = ""
		}
		switch r.PowerSeller {
		case "silver", "gold", "platinum":
		default:
			r.PowerSeller = ""
		}
		r.Protected = hasReputationProtection(row.Reputation.RealLevel, row.Reputation.ProtectionEndDate, row.Reputation.Excluded)
		r.Transactions.Period = boundedPeriod(r.Transactions.Period)
		r.Transactions.Total = nonnegativeCount(r.Transactions.Total)
		r.Transactions.Completed = nonnegativeCount(r.Transactions.Completed)
		r.Transactions.Canceled = nonnegativeCount(r.Transactions.Canceled)
		r.Metrics.Sales.Period = boundedPeriod(r.Metrics.Sales.Period)
		r.Metrics.Sales.Completed = nonnegativeCount(r.Metrics.Sales.Completed)
		r.Metrics.Claims = normalizeReputationRate(r.Metrics.Claims)
		r.Metrics.Delayed = normalizeReputationRate(r.Metrics.Delayed)
		r.Metrics.Cancellations = normalizeReputationRate(r.Metrics.Cancellations)
		result = &r
	}
	if matches != 1 {
		return nil
	}
	return result
}

func capacityFor(caps []listingCapacityRow, market Marketplace) *StoreListingCapacity {
	row, ok := matchListingCapacity(caps, market.SiteID, market.LogisticType, market.UserID.String())
	if !ok {
		return nil
	}
	result := &StoreListingCapacity{Quota: *row.Quota, Used: *row.Total}
	if *row.Quota != 0 {
		remaining := max(int64(0), *row.Quota-*row.Total)
		result.Remaining = &remaining
	}
	return result
}

// ReadStorePerformance is an explicit, bounded, read-only request. Never
// refresh OAuth, create tasks, poll, or use a displayed CAP as publication
// permission. The existing paced read gate owns cooldown across stores.
func (s *Service) ReadStorePerformance(ctx context.Context, owner, store string) (StorePerformance, error) {
	ctx, cancel := context.WithTimeout(withStoreOperationScope(ctx, owner, store, false), 12*time.Second)
	defer cancel()
	if !validUUID(owner) || !validUUID(store) {
		return StorePerformance{}, ErrStoreNotFound
	}
	row, err := s.snapshot(ctx, owner, store)
	if err != nil {
		return StorePerformance{}, err
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return StorePerformance{}, err
	}
	if !auth.Verified || !sellerID.MatchString(auth.SellerID) || len(auth.Markets) > 32 {
		return StorePerformance{}, ErrSiteNotAuthorized
	}
	if row.expires == nil || !row.expires.After(time.Now().Add(12*time.Second)) {
		return StorePerformance{}, ErrListingTokenExpired
	}
	// Reject ambiguous local scopes before any network request.
	seen := map[[2]string]bool{}
	for _, m := range auth.Markets {
		key := [2]string{m.SiteID, m.LogisticType}
		if !orderSitePattern.MatchString(m.SiteID) || m.SiteID == "CBT" || m.LogisticType == "" || len(m.LogisticType) > 40 || !sellerID.MatchString(m.UserID.String()) || m.UserID.String() == "0" || seen[key] {
			return StorePerformance{}, ErrSiteNotAuthorized
		}
		seen[key] = true
	}
	recheck := func() error {
		current, err := s.snapshot(ctx, owner, store)
		if err != nil {
			return err
		}
		if current.operationsPaused {
			return ErrStoreOperationsPaused
		}
		// Reuse the existing comparable read-authorization identity. It includes
		// seller, status, access ciphertext, expiry, and complete marketplace map.
		if priceAutomationAuthorization(current) != priceAutomationAuthorization(row) {
			return ErrListingAuthorizationChanged
		}
		return nil
	}
	return s.readStorePerformanceForAuthorization(ctx, auth, recheck)
}

func (s *Service) readStorePerformanceForAuthorization(ctx context.Context, auth AuthorizedStore, recheck func() error) (StorePerformance, error) {
	out := StorePerformance{Items: make([]StorePerformanceSite, 0, len(auth.Markets))}
	if len(auth.Markets) == 0 {
		return out, nil
	}
	var reputation reputationResponse
	if status, err := s.orderGET(ctx, auth.AccessToken, "/global/users/seller_reputation", &reputation); err == nil && status == http.StatusOK && reputation.UserID.String() == auth.SellerID && reputation.Site == "CBT" && reputation.Items != nil {
		now := time.Now().UTC()
		out.ReputationCheckedAt = &now
	}
	if err := recheck(); err != nil {
		return StorePerformance{}, err
	}
	var caps []listingCapacityRow
	if status, err := s.orderGET(ctx, auth.AccessToken, listingCapacityPath, &caps); err == nil && status == http.StatusOK && caps != nil {
		now := time.Now().UTC()
		out.CapacityCheckedAt = &now
	}
	if err := recheck(); err != nil {
		return StorePerformance{}, err
	}
	for _, m := range auth.Markets {
		item := StorePerformanceSite{Site: m.SiteID, Logistic: m.LogisticType}
		if out.ReputationCheckedAt != nil {
			item.Reputation = reputationFor(reputation, m)
		}
		if out.CapacityCheckedAt != nil {
			item.Capacity = capacityFor(caps, m)
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}
