package meli

import "encoding/json"

const listingCapacityPath = "/marketplace/users/cap"

// The CAP API is scoped to the authorized CBT parent. Both publication
// preflight and the informational view use this exact child identity contract.
type listingCapacityRow struct {
	Seller   json.Number `json:"user_id"`
	Site     string      `json:"site_id"`
	Logistic string      `json:"logistic_type"`
	Quota    *int64      `json:"quota"`
	Total    *int64      `json:"total_items"`
}

func matchListingCapacity(caps []listingCapacityRow, site, logistic, seller string) (listingCapacityRow, bool) {
	var result listingCapacityRow
	matches := 0
	for _, c := range caps {
		if c.Site == site && c.Logistic == logistic && c.Seller.String() == seller {
			matches++
			result = c
		}
	}
	return result, matches == 1 && result.Quota != nil && *result.Quota >= 0 && result.Total != nil && *result.Total >= 0
}
