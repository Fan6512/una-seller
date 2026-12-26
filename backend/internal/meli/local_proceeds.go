package meli

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"slices"
	"time"
)

// This is a read-only observation, never a dispatch permit. No Family PUT,
// automatic updates, draft approvals or production route are introduced.
type localProceedsItem struct {
	ID, Status string
	Site       string      `json:"site_id"`
	Seller     json.Number `json:"seller_id"`
	Tags       []string
	Net        struct {
		Amount   json.Number
		Currency string `json:"currency_id"`
	} `json:"net_proceeds"`
}
type proceedsObservation struct {
	binding                    priceAutomationAuthorizationKey
	owner, store, item, seller string
	scope                      ListingScope
	amount                     json.Number
}

func (s *Service) observeLocalProceeds(ctx context.Context, owner, store string, scope ListingScope, item string) (proceedsObservation, error) {
	var empty proceedsObservation
	switch scope.Site {
	case "MLA", "MLB", "MLC", "MLM", "MCO":
	default:
		return empty, ErrPublicationNotReady
	}
	if scope.Logistic != "remote" {
		return empty, ErrPublicationNotReady
	}
	ctx, cancel := context.WithTimeout(withStoreActionScope(ctx, owner, store, storePublish, false), 15*time.Second)
	defer cancel()
	if err := s.requireStoreAction(ctx, owner, store, storePublish, false); err != nil {
		return empty, err
	}
	row, child, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return empty, err
	}
	// #270 also verifies ownership of the cached listing before any GET.
	started := time.Now()
	check, err := s.GetPublishedPriceAutomation(ctx, owner, store, scope, item)
	if err != nil {
		return empty, err
	}
	if priceEditBlocker(item, check, started, time.Now()) != "update_contract_unverified" {
		return empty, ErrPublicationNotReady
	}
	stillCurrent := func() error {
		current, seller, err := s.listingScope(ctx, owner, store, scope)
		valid := err == nil && seller == child && priceAutomationAuthorization(current) == priceAutomationAuthorization(row) &&
			row.expires != nil && row.expires.After(time.Now()) &&
			s.requireStoreAction(ctx, owner, store, storePublish, false) == nil
		if !valid {
			return ErrListingAuthorizationChanged
		}
		if time.Since(started) > 9*time.Second {
			return ErrPublicationNotReady
		}
		return nil
	}
	if err := stillCurrent(); err != nil {
		return empty, err
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return empty, err
	}
	evidence, err := s.collectPublicationEvidence(ctx, auth)
	if err != nil {
		return empty, err
	}
	if evidence.Mode != "standard_up" || evidence.SellAllowed != "enabled" {
		return empty, ErrPublicationNotReady
	}
	matches := 0
	for _, site := range evidence.Sites {
		if site.SiteID == scope.Site && site.LogisticType == scope.Logistic {
			if site.UserProduct != "enabled" || site.PricingModel != "net_proceeds" {
				return empty, ErrPublicationNotReady
			}
			matches++
		}
	}
	if matches != 1 {
		return empty, ErrPublicationNotReady
	}
	if err := stillCurrent(); err != nil {
		return empty, err
	}
	var v localProceedsItem
	status, err := s.listingGET(ctx, auth.AccessToken, "/marketplace/items/"+item, &v, nil)
	if err != nil {
		return empty, err
	}
	if status != http.StatusOK || v.ID != item || v.Seller.String() != child || v.Site != scope.Site || v.Status != "active" || !slices.Contains(v.Tags, "net_proceeds_prices") || slices.Contains(v.Tags, "dynamic_standard_price") || v.Net.Currency != "USD" || !orderAmountPattern.MatchString(v.Net.Amount.String()) {
		return empty, ErrPublicationNotReady
	}
	if err := stillCurrent(); err != nil {
		return empty, err
	}
	return proceedsObservation{priceAutomationAuthorization(row), owner, store, item, child, scope, v.Net.Amount}, nil
}

// Compare exact USD decimal values without converting through binary floats.
func (before proceedsObservation) verifies(after proceedsObservation, want json.Number) bool {
	if !orderAmountPattern.MatchString(before.amount.String()) || !orderAmountPattern.MatchString(want.String()) || !orderAmountPattern.MatchString(after.amount.String()) || before.item == "" {
		return false
	}
	a, _ := new(big.Rat).SetString(after.amount.String())
	b, _ := new(big.Rat).SetString(want.String())
	before.amount = after.amount
	return before == after && a != nil && b != nil && b.Sign() > 0 && a.Cmp(b) == 0
}
