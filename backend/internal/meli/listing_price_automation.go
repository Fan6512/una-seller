package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrListingPriceAutomationListingMissing = errors.New("published listing was not found for this store and site")

type ListingPriceAutomationRule struct {
	RuleID string `json:"rule_id,omitempty"`
	Title  string `json:"title,omitempty"`
}

type ListingPriceAutomation struct {
	ItemID   string                     `json:"item_id"`
	Status   string                     `json:"status"`
	ItemRule ListingPriceAutomationRule `json:"item_rule"`
	MinPrice json.Number                `json:"min_price,omitempty"`
	MaxPrice json.Number                `json:"max_price,omitempty"`
}

type ListingPriceAutomationResult struct {
	ItemID     string                  `json:"item_id"`
	State      string                  `json:"state"`
	Automation *ListingPriceAutomation `json:"automation,omitempty"`
	CheckedAt  time.Time               `json:"checked_at"`
}

// GetPublishedPriceAutomation checks the selected, owner-scoped published item
// directly with Mercado Libre. The endpoint is read-only; only the two exact
// documented 404 codes are treated as definitive non-automation outcomes.
func (s *Service) GetPublishedPriceAutomation(ctx context.Context, owner, store string, scope ListingScope, listing string) (ListingPriceAutomationResult, error) {
	if !listingID.MatchString(listing) || scope.Site == "" || !strings.HasPrefix(listing, scope.Site) ||
		(scope.Site == "CBT" && scope.Logistic != "") ||
		(scope.Site != "CBT" && scope.Logistic == "") {
		return ListingPriceAutomationResult{}, ErrListingResponse
	}

	readCtx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()

	row, seller, err := s.listingScope(readCtx, owner, store, scope)
	if err != nil {
		return ListingPriceAutomationResult{}, err
	}
	if row.expires == nil || !row.expires.After(time.Now().Add(9*time.Second)) {
		return ListingPriceAutomationResult{}, ErrListingTokenExpired
	}

	// Never query the platform using a caller-supplied ID until the cached row
	// proves owner, store, site, logistic and current child-seller ownership.
	findListing := func(checkCtx context.Context, snapshot tokenSnapshot, child string) error {
		var found bool
		return s.db.QueryRow(checkCtx, `SELECT true
			FROM app.meli_published_listings item
			JOIN app.meli_store_connections c ON c.id=item.store_id
			WHERE (item.store_id,item.site_id,item.logistic_type,item.listing_id)=($1::uuid,$2,$3,$4)
			  AND item.details->>'seller_id'=$5 AND c.owner_user_id=$6::uuid AND c.status='connected'
			  AND c.marketplaces=$7::jsonb AND c.marketplaces_status=$8 AND c.access_token_ciphertext=$9
			  AND c.seller_id=$10 AND c.access_token_expires_at=$11`,
			store, scope.Site, scope.Logistic, listing, child, owner,
			snapshot.marketsJSON, snapshot.marketsStatus, snapshot.accessCipher, snapshot.sellerID, snapshot.expires).Scan(&found)
	}
	err = findListing(readCtx, row, seller)
	if errors.Is(err, pgx.ErrNoRows) {
		current, child, scopeErr := s.listingScope(readCtx, owner, store, scope)
		if scopeErr != nil {
			return ListingPriceAutomationResult{}, scopeErr
		}
		if bytes.Equal(row.accessCipher, current.accessCipher) && bytes.Equal(row.marketsJSON, current.marketsJSON) {
			return ListingPriceAutomationResult{}, ErrListingPriceAutomationListingMissing
		}
		switch err = findListing(readCtx, current, child); {
		case errors.Is(err, pgx.ErrNoRows):
			return ListingPriceAutomationResult{}, ErrListingPriceAutomationListingMissing
		case err != nil:
			return ListingPriceAutomationResult{}, err
		default:
			return ListingPriceAutomationResult{}, ErrListingAuthorizationChanged
		}
	}
	if err != nil {
		return ListingPriceAutomationResult{}, err
	}

	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return ListingPriceAutomationResult{}, err
	}

	key := priceAutomationReadKey{
		owner: owner, store: store, site: scope.Site, logistic: scope.Logistic, listing: listing,
		seller: seller, merchant: row.sellerID, token: sha256.Sum256(row.accessCipher), markets: sha256.Sum256(row.marketsJSON),
	}
	result, err := s.priceAutomationReads.read(readCtx, key, func(requestCtx context.Context) (ListingPriceAutomationResult, error) {
		// Dedicated interactive budget; never consume the background worker gate.
		release, _, err := s.priceAutomationGate.acquire(requestCtx)
		if err != nil {
			return ListingPriceAutomationResult{}, err
		}
		defer release()
		if err := findListing(requestCtx, row, seller); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				err = ErrListingAuthorizationChanged
			}
			return ListingPriceAutomationResult{}, err
		}
		if !row.expires.After(time.Now()) {
			return ListingPriceAutomationResult{}, ErrListingTokenExpired
		}
		return s.readPriceAutomation(requestCtx, auth.AccessToken, listing)
	})
	if err != nil {
		return ListingPriceAutomationResult{}, err
	}
	// Every waiter rechecks its own authorization, even when sharing the GET.
	if err := findListing(readCtx, row, seller); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrListingAuthorizationChanged
		}
		return ListingPriceAutomationResult{}, err
	}
	return result, nil
}

func (s *Service) readPriceAutomation(ctx context.Context, token, listing string) (ListingPriceAutomationResult, error) {
	var automation ListingPriceAutomation
	var timing listingGETTiming
	status, err := s.listingGET(ctx, token,
		"/marketplace/items/"+listing+"/prices/automate", &automation, &timing)
	if status == http.StatusTooManyRequests {
		s.priceAutomationGate.cooldown(timing.retryAfter)
	}
	checkedAt := time.Now().UTC()
	switch {
	case errors.Is(err, ErrListingPriceAutomationNotFound):
		return ListingPriceAutomationResult{ItemID: listing, State: "inactive", CheckedAt: checkedAt}, nil
	case errors.Is(err, ErrListingPriceAutomationNotApplicable):
		return ListingPriceAutomationResult{ItemID: listing, State: "not_applicable", CheckedAt: checkedAt}, nil
	case err != nil:
		return ListingPriceAutomationResult{}, err
	}
	if status != http.StatusOK || automation.ItemID != listing || strings.TrimSpace(automation.Status) == "" {
		return ListingPriceAutomationResult{}, ErrListingResponse
	}

	// Any existing automation record remains protected, including an INACTIVE
	// record: external price edits can deactivate or desynchronize platform rules.
	return ListingPriceAutomationResult{
		ItemID: listing, State: "protected", Automation: &automation, CheckedAt: checkedAt,
	}, nil
}
