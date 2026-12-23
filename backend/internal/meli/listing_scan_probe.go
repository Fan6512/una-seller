package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	listingScanProbePageDelay = time.Second
	listingScanProbeMaxPages  = 10000
	listingScanProbeMaxItems  = 1000000
)

// ListingScanProbeReport contains counts only. It never exposes listing IDs,
// scroll tokens, OAuth tokens, owner IDs, or raw provider responses.
type ListingScanProbeReport struct {
	StoreNickname   string                        `json:"store_nickname"`
	ReadOnly        bool                          `json:"read_only"`
	StartedAt       time.Time                     `json:"started_at"`
	FinishedAt      time.Time                     `json:"finished_at"`
	TotalScopes     int                           `json:"total_scopes"`
	CompletedScopes int                           `json:"completed_scopes"`
	Scopes          []ListingScanProbeScopeReport `json:"scopes"`
}

type ListingScanProbeScopeReport struct {
	SiteID            string `json:"site_id"`
	LogisticType      string `json:"logistic_type"`
	Pages             int    `json:"pages"`
	ReturnedIDs       int    `json:"returned_ids"`
	UniqueIDs         int    `json:"unique_ids"`
	DuplicateIDs      int    `json:"duplicate_ids"`
	ReportedTotal     *int   `json:"reported_total,omitempty"`
	TotalChanged      bool   `json:"total_changed"`
	TerminalEmptyPage bool   `json:"terminal_empty_page"`
	Complete          bool   `json:"complete"`
	ErrorCode         string `json:"error_code,omitempty"`
}

// NewReadOnlyListingScanProbe creates a service for a one-off diagnostic.
// It has no OAuth refresh path and does not enable or start the listing worker.
func NewReadOnlyListingScanProbe(db *pgxpool.Pool, encryptionKey string) (*Service, error) {
	if db == nil {
		return nil, errors.New("listing scan probe database is required")
	}
	cipher, err := NewTokenCipher(encryptionKey)
	if err != nil {
		return nil, errors.New("listing scan probe encryption key is invalid")
	}
	return &Service{
		db:     db,
		cipher: cipher,
		client: &http.Client{
			Timeout: 12 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		apiURL: apiEndpoint,
	}, nil
}

// ProbeListingScan reads one exact connected store, decrypts its existing
// access token in memory without refreshing it, then scans each verified
// site/logistics child seller using official GET requests only.
func (s *Service) ProbeListingScan(ctx context.Context, expectedNickname string) (ListingScanProbeReport, error) {
	started := time.Now().UTC()
	report := ListingScanProbeReport{
		StoreNickname: expectedNickname,
		ReadOnly:      true,
		StartedAt:     started,
		Scopes:        []ListingScanProbeScopeReport{},
	}
	finish := func() {
		report.FinishedAt = time.Now().UTC()
	}
	if s == nil || s.db == nil || s.cipher == nil || s.client == nil || s.apiURL == "" ||
		strings.TrimSpace(expectedNickname) == "" {
		finish()
		return report, errors.New("listing scan probe configuration is invalid")
	}

	var matches int
	var operationsPaused bool
	var owner, storeID, nickname, parentSeller, status, marketsStatus string
	var accessCipher, marketsJSON []byte
	var expires *time.Time
	if err := s.db.QueryRow(ctx, `SELECT count(*) OVER(),owner_user_id::text,id::text,nickname,seller_id,status,
		access_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status,NOT operations_enabled
		FROM app.meli_store_connections WHERE nickname=$1 ORDER BY id LIMIT 2`, expectedNickname).
		Scan(&matches, &owner, &storeID, &nickname, &parentSeller, &status, &accessCipher, &expires, &marketsJSON, &marketsStatus, &operationsPaused); err != nil {
		finish()
		return report, errors.New("listing scan probe store lookup failed")
	}
	if matches != 1 || nickname != expectedNickname || !sellerID.MatchString(parentSeller) {
		finish()
		return report, errors.New("listing scan probe store nickname is not unique or identity is invalid")
	}
	ctx = withStoreOperationScope(ctx, owner, storeID, false)
	if operationsPaused {
		finish()
		return report, ErrStoreOperationsPaused
	}
	if err := tokenStatusError(status); err != nil {
		finish()
		return report, errors.New("listing scan probe store is not connected")
	}
	// Read only the encrypted Access Token. Never read, decrypt, refresh, or
	// rotate the stored Refresh Token during this one-off diagnostic.
	if expires == nil || !expires.After(time.Now().Add(2*time.Minute)) {
		finish()
		return report, errors.New("listing scan probe access token is expired or too close to expiry")
	}
	if marketsStatus != "verified" {
		finish()
		return report, errors.New("listing scan probe marketplace mapping is not verified")
	}
	token, err := s.cipher.Open(accessCipher, tokenAAD(owner, parentSeller, "access"))
	if err != nil {
		finish()
		return report, errors.New("listing scan probe access token could not be decrypted")
	}

	var markets []Marketplace
	if err := json.Unmarshal(marketsJSON, &markets); err != nil || len(markets) == 0 || len(markets) > 32 {
		finish()
		return report, errors.New("listing scan probe marketplace mapping is invalid")
	}
	auth := AuthorizedStore{SellerID: parentSeller, AccessToken: token, Markets: markets, Verified: true}
	sort.Slice(markets, func(i, j int) bool {
		if markets[i].SiteID == markets[j].SiteID {
			return markets[i].LogisticType < markets[j].LogisticType
		}
		return markets[i].SiteID < markets[j].SiteID
	})

	report.TotalScopes = len(markets)
	seenScopes := make(map[[2]string]bool, len(markets))
	for _, market := range markets {
		site, logistic, childSeller := market.SiteID, market.LogisticType, market.UserID.String()
		key := [2]string{site, logistic}
		if len(site) < 3 || len(site) > 8 || site != strings.ToUpper(site) ||
			strings.TrimSpace(logistic) == "" || logistic != strings.TrimSpace(logistic) ||
			!sellerID.MatchString(childSeller) || seenScopes[key] {
			finish()
			return report, errors.New("listing scan probe marketplace scope is invalid")
		}
		seenScopes[key] = true

		scopeReport, scanErr := s.scanListingProbeScope(ctx, auth.AccessToken, site, logistic, childSeller, listingScanProbePageDelay)
		report.Scopes = append(report.Scopes, scopeReport)
		if scanErr != nil {
			finish()
			return report, errors.New("listing scan probe stopped before all scopes completed")
		}
		report.CompletedScopes++
	}
	finish()
	return report, nil
}

func (s *Service) scanListingProbeScope(ctx context.Context, token, site, logistic, seller string, pageDelay time.Duration) (ListingScanProbeScopeReport, error) {
	result := ListingScanProbeScopeReport{SiteID: site, LogisticType: logistic}
	seenIDs := make(map[string]struct{})
	seenPages := make(map[string]struct{})
	scrollID := ""
	var reportedTotal *int

	for result.Pages < listingScanProbeMaxPages {
		if result.Pages > 0 && pageDelay > 0 {
			timer := time.NewTimer(pageDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				result.ErrorCode = listingScanProbeErrorCode(ctx.Err())
				return result, ctx.Err()
			case <-timer.C:
			}
		}

		var timing listingGETTiming
		page, err := s.fetchListingScanPage(ctx, token, seller, scrollID, &timing)
		if err != nil {
			result.ErrorCode = listingScanProbeErrorCode(err)
			return result, err
		}
		result.Pages++
		if page.Paging.Total != nil {
			current := *page.Paging.Total
			if reportedTotal != nil && *reportedTotal != current {
				result.TotalChanged = true
			}
			reportedTotal = &current
			result.ReportedTotal = &current
		}

		if len(page.IDs) == 0 {
			result.TerminalEmptyPage = page.ScrollID == ""
			switch {
			case page.ScrollID != "":
				result.ErrorCode = "terminal_cursor_present"
			case reportedTotal == nil:
				result.ErrorCode = "reported_total_missing"
			case result.TotalChanged:
				result.ErrorCode = "reported_total_changed"
			case result.UniqueIDs != *reportedTotal:
				result.ErrorCode = "unique_count_mismatch"
			default:
				result.Complete = true
				return result, nil
			}
			return result, errors.New("listing scan did not reach a verifiable terminal page")
		}

		signature := strings.Join(page.IDs, "\n")
		if _, exists := seenPages[signature]; exists {
			result.ErrorCode = "repeated_page"
			return result, errors.New("listing scan repeated a page")
		}
		seenPages[signature] = struct{}{}

		result.ReturnedIDs += len(page.IDs)
		for _, id := range page.IDs {
			if _, exists := seenIDs[id]; exists {
				result.DuplicateIDs++
				continue
			}
			seenIDs[id] = struct{}{}
			result.UniqueIDs++
			if result.UniqueIDs > listingScanProbeMaxItems {
				result.ErrorCode = "item_safety_limit"
				return result, errors.New("listing scan exceeded the probe safety limit")
			}
		}
		scrollID = page.ScrollID
	}
	result.ErrorCode = "page_safety_limit"
	return result, errors.New("listing scan exceeded the page safety limit")
}

func listingScanProbeErrorCode(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, ErrListingIdentity):
		return "seller_id_mismatch"
	case errors.Is(err, ErrListingResponse):
		return "invalid_scan_response"
	case errors.Is(err, ErrListingTransport):
		return "transport_error"
	}
	var platform ListingPlatformError
	if errors.As(err, &platform) {
		return fmt.Sprintf("http_%d", int(platform))
	}
	return "request_failed"
}
