package meli

import (
	"context"
	"encoding/json"
	"net/url"
)

// listingScanPage is one read-only CBT search page. ScrollID is opaque and
// must not be logged or exposed to desktop clients. The worker must persist
// the page's IDs before advancing its cursor.
type listingScanPage struct {
	ScrollID string      `json:"scroll_id"`
	Seller   json.Number `json:"seller_id"`
	IDs      []string    `json:"results"`
	Paging   struct {
		Total *int `json:"total"`
		Limit *int `json:"limit"`
	} `json:"paging"`
}

func listingScanPath(seller, scrollID string) (string, error) {
	if !sellerID.MatchString(seller) {
		return "", ErrListingIdentity
	}
	query := url.Values{"search_type": {"scan"}}
	if scrollID != "" {
		query.Set("scroll_id", scrollID)
	}
	return "/marketplace/users/" + seller + "/items/search?" + query.Encode(), nil
}

func (p listingScanPage) validate(seller string) error {
	if p.Seller.String() != seller {
		return ErrListingIdentity
	}
	// A missing/null results field is not evidence of reaching the end.
	if p.IDs == nil || (p.Paging.Total != nil && *p.Paging.Total < 0) ||
		(p.Paging.Limit != nil && (*p.Paging.Limit <= 0 || len(p.IDs) > *p.Paging.Limit)) {
		return ErrListingResponse
	}
	// A nonempty page needs a continuation cursor. Do not silently
	// truncate a scan if the platform omits it.
	if len(p.IDs) > 0 && p.ScrollID == "" {
		return ErrListingResponse
	}
	for _, id := range p.IDs {
		if !listingID.MatchString(id) {
			return ErrListingResponse
		}
	}
	return nil
}

// fetchListingScanPage does not modify the existing listing cache or cursor.
// The durable worker is responsible for authorization, pacing, retries,
// deduplication, and atomic checkpoint persistence.
func (s *Service) fetchListingScanPage(ctx context.Context, token, seller, scrollID string, timing *listingGETTiming) (listingScanPage, error) {
	path, err := listingScanPath(seller, scrollID)
	if err != nil {
		return listingScanPage{}, err
	}
	var page listingScanPage
	if _, err := s.listingGET(ctx, token, path, &page, timing); err != nil {
		return listingScanPage{}, err
	}
	if err := page.validate(seller); err != nil {
		return listingScanPage{}, err
	}
	return page, nil
}
