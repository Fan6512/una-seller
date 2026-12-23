package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/jackc/pgx/v5"
)

var (
	ErrClaimActionsDisabled   = errors.New("claim actions disabled")
	ErrClaimActionUnknown     = errors.New("claim action outcome unknown; platform recheck required")
	ErrClaimActionRejected    = errors.New("claim action explicitly rejected or superseded")
	ErrClaimActionRestricted  = errors.New("claim actions are restricted for this seller")
	ErrClaimActionNotFound    = errors.New("claim action receipt not found")
	ErrClaimActionUnavailable = errors.New("claim action is not currently available")
	ErrClaimActionConflict    = errors.New("claim action request or confirmed offer changed")
)

var claimActionDecimal = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,8})?$`)

type ClaimRefundOffer struct {
	Amount     string `json:"amount"`
	Percentage string `json:"percentage"`
}

type ClaimActionOperation struct {
	RequestID               string     `json:"request_id"`
	Action                  string     `json:"action"`
	State                   string     `json:"state"`
	Percentage              string     `json:"percentage,omitempty"`
	Amount                  string     `json:"amount,omitempty"`
	CurrencyID              string     `json:"currency_id,omitempty"`
	ClaimStatus             string     `json:"claim_status,omitempty"`
	ClaimStage              string     `json:"claim_stage,omitempty"`
	ResolutionReason        string     `json:"resolution_reason,omitempty"`
	ExpectedResolution      string     `json:"expected_resolution,omitempty"`
	ExpectedResolutionState string     `json:"expected_resolution_status,omitempty"`
	CheckReason             string     `json:"check_reason,omitempty"`
	CreatedAt               time.Time  `json:"created_at"`
	LastCheckedAt           *time.Time `json:"last_checked_at,omitempty"`
	revision                int64
	dispatched              bool
	dispatchedAt            *time.Time
	postReturnedAt          *time.Time
	postResponseOK          bool
	baseline                []byte
}

type ClaimActionOptions struct {
	ClaimStatus      string                `json:"claim_status"`
	Stage            string                `json:"stage"`
	ClaimType        string                `json:"claim_type"`
	ReasonCode       string                `json:"reason_code"`
	ResolutionReason string                `json:"resolution_reason,omitempty"`
	AllowedActions   []string              `json:"allowed_actions"`
	CurrencyID       string                `json:"currency_id,omitempty"`
	Offers           []ClaimRefundOffer    `json:"available_offers,omitempty"`
	CanOpenDispute   bool                  `json:"can_open_dispute"`
	CanPartialRefund bool                  `json:"can_partial_refund"`
	CanRefund        bool                  `json:"can_refund"`
	Operation        *ClaimActionOperation `json:"operation,omitempty"`
}

type ClaimActionRequest struct {
	AfterSalesTarget
	Action     string `json:"action"`
	RequestID  string `json:"request_id"`
	Percentage string `json:"percentage,omitempty"`
	Amount     string `json:"amount,omitempty"`
	CurrencyID string `json:"currency_id,omitempty"`
	Confirmed  bool   `json:"confirmed"`
}

type claimActionSnapshot struct {
	auth       AuthorizedStore
	job        notifications.Job
	notice     marketplaceStatusNotice
	resolution string
	expected   []claimExpectedResolution
}

type claimExpectedResolution struct {
	PlayerRole         string      `json:"player_role"`
	UserID             json.Number `json:"user_id"`
	ExpectedResolution string      `json:"expected_resolution"`
	Status             string      `json:"status"`
	DateCreated        time.Time   `json:"date_created"`
	LastUpdated        time.Time   `json:"last_updated"`
	Details            []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"details"`
}

type claimActionHistoryEntry struct {
	ActionName  string    `json:"action_name"`
	PlayerRole  string    `json:"player_role"`
	ClaimStage  string    `json:"claim_stage"`
	ClaimStatus string    `json:"claim_status"`
	DateCreated time.Time `json:"date_created"`
}

type claimAvailableOffers struct {
	CurrencyID      string `json:"currency_id"`
	AvailableOffers []struct {
		Amount     json.Number `json:"amount"`
		Percentage json.Number `json:"percentage"`
	} `json:"available_offers"`
}

func claimActionBlocking(state string) bool {
	switch state {
	case "reserved", "verifying", "unknown", "submitted":
		return true
	default:
		return false
	}
}

func claimReasonType(reason string) string {
	if len(reason) >= 3 {
		return reason[:3]
	}
	return ""
}

func claimActionHas(actions, action string) bool {
	for _, candidate := range strings.Split(actions, ",") {
		if candidate == action {
			return true
		}
	}
	return false
}

func claimDecimalValid(value string, allowZero bool) bool {
	if !claimActionDecimal.MatchString(value) {
		return false
	}
	r, ok := new(big.Rat).SetString(value)
	if !ok {
		return false
	}
	if allowZero {
		return r.Sign() >= 0
	}
	return r.Sign() > 0
}

func claimDecimalEqual(a, b string) bool {
	left, okLeft := new(big.Rat).SetString(a)
	right, okRight := new(big.Rat).SetString(b)
	return okLeft && okRight && left.Cmp(right) == 0
}

func claimModel6Forbidden(body []byte) bool {
	var response struct {
		Code    int    `json:"code"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	return json.Unmarshal(body, &response) == nil &&
		response.Code == http.StatusForbidden &&
		response.Error == "forbidden_error" &&
		response.Message == "Forbidden for CBT model 6 sellers."
}

// claimActionReadKey opts into narrow error classification without changing the
// shared order read pacing, cooldown, or the error contract of other callers.
type claimActionReadKey struct{}

func (s *Service) claimActionGET(ctx context.Context, token, path string, target *json.RawMessage) (int, error) {
	return s.orderGET(context.WithValue(ctx, claimActionReadKey{}, true), token, path, target)
}

func (s *Service) readClaimActionSnapshot(ctx context.Context, owner string, target AfterSalesTarget) (claimActionSnapshot, error) {
	return s.readClaimActionSnapshotFor(ctx, owner, target, storePlatformSideEffect)
}

// Existing receipt reconciliation only reads claim state and action evidence.
// It is distinct from new-action preflight and must work under read-only protection.
func (s *Service) readClaimActionSnapshotFor(ctx context.Context, owner string, target AfterSalesTarget, action storeBusinessAction) (claimActionSnapshot, error) {
	ctx = withStoreActionScope(ctx, owner, target.Store, action, false)
	if !target.valid(owner, "marketplace_claims") {
		return claimActionSnapshot{}, ErrInvalidAfterSalesFilter
	}
	var parent string
	err := s.db.QueryRow(ctx, `SELECT parent_seller_id FROM app.meli_claim_notifications
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5`,
		owner, target.Store, target.Site, target.Seller, target.Resource).Scan(&parent)
	if errors.Is(err, pgx.ErrNoRows) {
		return claimActionSnapshot{}, ErrSiteNotAuthorized
	}
	if err != nil {
		return claimActionSnapshot{}, err
	}
	// Preserve the exact local claim scope contract before consulting the
	// store's execution policy. A foreign owner must not learn store state.
	if err := s.requireStoreAction(ctx, owner, target.Store, action, false); err != nil {
		return claimActionSnapshot{}, err
	}
	auth, err := s.RequireStoreConnection(ctx, owner, target.Store)
	if err != nil {
		return claimActionSnapshot{}, err
	}
	child, err := customerSeller(auth, target.Seller, target.Seller, target.Site)
	if err != nil || child != target.Seller || auth.SellerID != parent {
		return claimActionSnapshot{}, notifications.ErrScope
	}
	job := notifications.Job{
		OwnerID: owner, StoreID: target.Store, ParentSellerID: parent,
		NotificationUserID: target.Seller, Topic: "marketplace_claims", ResourceID: target.Resource,
	}
	var raw json.RawMessage
	status, err := s.claimActionGET(ctx, auth.AccessToken, "/marketplace/v2/claims/"+target.Resource, &raw)
	if err != nil {
		return claimActionSnapshot{}, err
	}
	if status != http.StatusOK {
		return claimActionSnapshot{}, ListingPlatformError(status)
	}
	notice, err := decodeMarketplaceStatusNotice(raw, job, auth, time.Now().UTC())
	if err != nil || notice.seller != target.Seller || notice.site != target.Site || notice.claim.sellerRoleCount != 1 || notice.claim.otherRoleCount != 1 || notice.otherID == "" {
		return claimActionSnapshot{}, notifications.ErrScope
	}
	var envelope struct {
		Resolution *struct {
			Reason string `json:"reason"`
		} `json:"resolution"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return claimActionSnapshot{}, ErrOrderInvalidResponse
	}
	resolution := ""
	if envelope.Resolution != nil {
		resolution = envelope.Resolution.Reason
	}
	if err := recheckNotificationSiteSeller(ctx, s.db, job, notice.sourceSeller, target.Seller, target.Site); err != nil {
		return claimActionSnapshot{}, err
	}
	return claimActionSnapshot{auth: auth, job: job, notice: notice, resolution: resolution}, nil
}

func (s *Service) readClaimExpectedResolutions(ctx context.Context, auth AuthorizedStore, claimID string) ([]claimExpectedResolution, error) {
	var raw json.RawMessage
	status, err := s.claimActionGET(ctx, auth.AccessToken, "/marketplace/v2/claims/"+claimID+"/expected-resolutions", &raw)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, ListingPlatformError(status)
	}
	var result []claimExpectedResolution
	if json.Unmarshal(raw, &result) != nil {
		return nil, ErrOrderInvalidResponse
	}
	if result == nil {
		result = []claimExpectedResolution{}
	}
	if len(result) > 32 {
		return nil, ErrOrderInvalidResponse
	}
	for _, item := range result {
		if item.ExpectedResolution == "" || (item.Status != "pending" && item.Status != "accepted" && item.Status != "rejected") {
			return nil, ErrOrderInvalidResponse
		}
		if item.Details != nil && len(item.Details) > 32 {
			return nil, ErrOrderInvalidResponse
		}
	}
	return result, nil
}

func (s *Service) readClaimAvailableOffers(ctx context.Context, auth AuthorizedStore, claimID string) (string, []ClaimRefundOffer, error) {
	var raw json.RawMessage
	status, err := s.claimActionGET(ctx, auth.AccessToken, "/marketplace/v2/claims/"+claimID+"/partial-refund/available-offers", &raw)
	if err != nil {
		return "", nil, err
	}
	if status != http.StatusOK {
		return "", nil, ListingPlatformError(status)
	}
	var response claimAvailableOffers
	if json.Unmarshal(raw, &response) != nil || response.CurrencyID == "" ||
		!regexp.MustCompile(`^[A-Z]{3,8}$`).MatchString(response.CurrencyID) ||
		response.AvailableOffers == nil || len(response.AvailableOffers) == 0 || len(response.AvailableOffers) > 20 {
		return "", nil, ErrOrderInvalidResponse
	}
	offers := make([]ClaimRefundOffer, 0, len(response.AvailableOffers))
	seen := make(map[string]bool, len(response.AvailableOffers))
	for _, offer := range response.AvailableOffers {
		amount, percentage := offer.Amount.String(), offer.Percentage.String()
		if !claimDecimalValid(amount, false) || !claimPercentageValid(percentage) {
			return "", nil, ErrOrderInvalidResponse
		}
		rational, _ := new(big.Rat).SetString(percentage)
		key := rational.RatString()
		if seen[key] {
			return "", nil, ErrOrderInvalidResponse
		}
		seen[key] = true
		offers = append(offers, ClaimRefundOffer{Amount: amount, Percentage: percentage})
	}
	return response.CurrencyID, offers, nil
}

func expectedResolutionFor(resolutions []claimExpectedResolution, value, userID, status string) *claimExpectedResolution {
	if userID == "" {
		return nil
	}
	var match *claimExpectedResolution
	for i := range resolutions {
		item := &resolutions[i]
		if item.ExpectedResolution == value && item.Status == status &&
			item.UserID.String() == userID && item.PlayerRole == "complainant" {
			if match != nil {
				return nil
			}
			match = item
		}
	}
	return match
}

func expectedResolutionDetail(item *claimExpectedResolution, key string) string {
	if item == nil {
		return ""
	}
	value := ""
	found := false
	for _, detail := range item.Details {
		if detail.Key == key {
			if found {
				return ""
			}
			value, found = detail.Value, true
		}
	}
	return value
}

func (s *Service) ClaimActionOptions(ctx context.Context, owner string, target AfterSalesTarget) (ClaimActionOptions, error) {
	ctx = withStoreOperationScope(ctx, owner, target.Store, false)
	if !s.cfg.AfterSalesClaimActionsEnabled {
		return ClaimActionOptions{}, ErrClaimActionsDisabled
	}
	if !target.valid(owner, "marketplace_claims") {
		return ClaimActionOptions{}, ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	operation, err := s.latestClaimAction(ctx, owner, target)
	if err != nil {
		return ClaimActionOptions{}, err
	}
	if operation != nil && claimActionBlocking(operation.State) {
		return ClaimActionOptions{ClaimStatus: operation.ClaimStatus, Stage: operation.ClaimStage, Operation: operation, AllowedActions: []string{}}, nil
	}
	snapshot, err := s.readClaimActionSnapshot(ctx, owner, target)
	if err != nil {
		return ClaimActionOptions{}, err
	}
	expected, err := s.readClaimExpectedResolutions(ctx, snapshot.auth, target.Resource)
	if err != nil {
		return ClaimActionOptions{}, err
	}
	snapshot.expected = expected
	n := snapshot.notice
	options := ClaimActionOptions{
		ClaimStatus: n.status, Stage: n.stage, ClaimType: claimReasonType(n.reason),
		ReasonCode: n.reason, ResolutionReason: snapshot.resolution,
		AllowedActions: []string{},
	}
	if n.actions != "" {
		options.AllowedActions = strings.Split(n.actions, ",")
	}
	operation, err = s.latestClaimAction(ctx, owner, target)
	if err != nil {
		return ClaimActionOptions{}, err
	}
	options.Operation = operation
	blocked := operation != nil && claimActionBlocking(operation.State)
	if n.status != "opened" || !n.claim.actionsKnown || blocked {
		return options, nil
	}
	options.CanOpenDispute = n.stage == "claim" && claimActionHas(n.actions, "open_dispute")
	options.CanRefund = claimActionHas(n.actions, "refund")
	returnProduct := expectedResolutionFor(expected, "return_product", n.otherID, "pending")
	if n.status == "opened" && n.stage == "claim" && n.claim.sellerRole == "respondent" && strings.HasPrefix(n.reason, "PDD") &&
		claimActionHas(n.actions, "allow_partial_refund") && returnProduct != nil {
		currency, offers, offerErr := s.readClaimAvailableOffers(ctx, snapshot.auth, target.Resource)
		if offerErr != nil {
			if errors.Is(offerErr, ListingPlatformError(http.StatusForbidden)) || errors.Is(offerErr, ErrClaimActionRestricted) {
				return options, offerErr
			}
			// Partial refund is unavailable when the platform cannot prove its
			// current offers; full refund and mediation remain independently gated.
		} else {
			options.CurrencyID = currency
			options.Offers = offers
			options.CanPartialRefund = len(offers) > 0
		}
	}
	return options, nil
}

func (s *Service) latestClaimAction(ctx context.Context, owner string, target AfterSalesTarget) (*ClaimActionOperation, error) {
	var operation ClaimActionOperation
	err := s.db.QueryRow(ctx, `SELECT request_id::text,action_type,state,COALESCE(trim_scale(percentage)::text,''),
 COALESCE(trim_scale(amount)::text,''),COALESCE(currency_id,''),COALESCE(claim_status,''),
 COALESCE(claim_stage,''),COALESCE(resolution_reason,''),COALESCE(expected_resolution,''),
 COALESCE(expected_resolution_status,''),COALESCE(check_reason,''),created_at,last_checked_at,revision,dispatched,dispatched_at,post_returned_at,post_response_ok,baseline
 FROM app.meli_claim_actions WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3
 AND seller_id=$4 AND claim_id=$5 ORDER BY (state IN ('reserved','verifying','unknown','submitted')) DESC,created_at DESC,id DESC LIMIT 1`,
		owner, target.Store, target.Site, target.Seller, target.Resource).Scan(
		&operation.RequestID, &operation.Action, &operation.State, &operation.Percentage,
		&operation.Amount, &operation.CurrencyID, &operation.ClaimStatus, &operation.ClaimStage,
		&operation.ResolutionReason, &operation.ExpectedResolution, &operation.ExpectedResolutionState,
		&operation.CheckReason, &operation.CreatedAt, &operation.LastCheckedAt, &operation.revision, &operation.dispatched, &operation.dispatchedAt, &operation.postReturnedAt, &operation.postResponseOK, &operation.baseline)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &operation, nil
}

func (s *Service) claimActionByRequest(ctx context.Context, owner string, target AfterSalesTarget, requestID string) (*ClaimActionOperation, error) {
	var operation ClaimActionOperation
	err := s.db.QueryRow(ctx, `SELECT request_id::text,action_type,state,COALESCE(trim_scale(percentage)::text,''),
 COALESCE(trim_scale(amount)::text,''),COALESCE(currency_id,''),COALESCE(claim_status,''),
 COALESCE(claim_stage,''),COALESCE(resolution_reason,''),COALESCE(expected_resolution,''),
 COALESCE(expected_resolution_status,''),COALESCE(check_reason,''),created_at,last_checked_at,revision,dispatched,dispatched_at,post_returned_at,post_response_ok,baseline
 FROM app.meli_claim_actions WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3
 AND seller_id=$4 AND claim_id=$5 AND request_id=$6`,
		owner, target.Store, target.Site, target.Seller, target.Resource, requestID).Scan(
		&operation.RequestID, &operation.Action, &operation.State, &operation.Percentage,
		&operation.Amount, &operation.CurrencyID, &operation.ClaimStatus, &operation.ClaimStage,
		&operation.ResolutionReason, &operation.ExpectedResolution, &operation.ExpectedResolutionState,
		&operation.CheckReason, &operation.CreatedAt, &operation.LastCheckedAt, &operation.revision, &operation.dispatched, &operation.dispatchedAt, &operation.postReturnedAt, &operation.postResponseOK, &operation.baseline)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &operation, nil
}

func (s *Service) readClaimActionReceipt(ctx context.Context, owner string, target AfterSalesTarget, requestID string) (*ClaimActionOperation, error) {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	defer cancel()
	return s.claimActionByRequest(readCtx, owner, target, requestID)
}

func (s *Service) reserveClaimAction(ctx context.Context, owner string, request ClaimActionRequest, auth AuthorizedStore, notice marketplaceStatusNotice, offer *ClaimRefundOffer, currency string, baseline []byte) (ClaimActionOperation, bool, error) {
	var operation ClaimActionOperation
	created := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := checkLockedStoreAction(ctx, tx, owner, request.Store, storePlatformSideEffect, false); err != nil {
			return err
		}
		var parent string
		err := tx.QueryRow(ctx, `SELECT parent_seller_id FROM app.meli_claim_notifications
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5
 FOR UPDATE`, owner, request.Store, request.Site, request.Seller, request.Resource).Scan(&parent)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSiteNotAuthorized
		}
		if err != nil {
			return err
		}
		if parent != auth.SellerID {
			return notifications.ErrScope
		}
		err = tx.QueryRow(ctx, `SELECT request_id::text,action_type,state,COALESCE(trim_scale(percentage)::text,''),
 COALESCE(trim_scale(amount)::text,''),COALESCE(currency_id,''),COALESCE(claim_status,''),
 COALESCE(claim_stage,''),COALESCE(resolution_reason,''),COALESCE(expected_resolution,''),
 COALESCE(expected_resolution_status,''),COALESCE(check_reason,''),created_at,last_checked_at,revision,dispatched,dispatched_at,post_returned_at,post_response_ok,baseline
 FROM app.meli_claim_actions WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3
 AND seller_id=$4 AND claim_id=$5 AND request_id=$6 FOR UPDATE`,
			owner, request.Store, request.Site, request.Seller, request.Resource, request.RequestID).Scan(
			&operation.RequestID, &operation.Action, &operation.State, &operation.Percentage,
			&operation.Amount, &operation.CurrencyID, &operation.ClaimStatus, &operation.ClaimStage,
			&operation.ResolutionReason, &operation.ExpectedResolution, &operation.ExpectedResolutionState,
			&operation.CheckReason, &operation.CreatedAt, &operation.LastCheckedAt, &operation.revision, &operation.dispatched, &operation.dispatchedAt, &operation.postReturnedAt, &operation.postResponseOK, &operation.baseline)
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		sealed, err := claimRequestSealed(ctx, tx, owner, request.AfterSalesTarget, request.RequestID)
		if err != nil {
			return err
		}
		if sealed {
			return ErrClaimActionRejected
		}
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_claim_actions
 WHERE site_id=$1 AND seller_id=$2 AND claim_id=$3
 AND state IN ('reserved','verifying','unknown','submitted'))`,
			request.Site, request.Seller, request.Resource).Scan(&active); err != nil {
			return err
		}
		if active {
			return ErrClaimActionUnknown
		}
		percentage, amount := "", ""
		if offer != nil {
			percentage, amount = offer.Percentage, offer.Amount
		}
		err = tx.QueryRow(ctx, `INSERT INTO app.meli_claim_actions
 (store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state,
  percentage,amount,currency_id,claim_status,claim_stage,source_last_updated,baseline)
 SELECT id,owner_user_id,$3,$4,$5,$6,$7,'reserved',
        NULLIF($8,'')::numeric,NULLIF($9,'')::numeric,$10,$11,$12,$13,$15::jsonb
 FROM app.meli_store_connections
 WHERE id=$1 AND owner_user_id=$2 AND access_token_ciphertext=$14
   AND access_token_expires_at>now() AND status='connected' AND marketplaces_status='verified'
   AND EXISTS (SELECT 1 FROM jsonb_array_elements(marketplaces) AS market WHERE market->>'site_id'=$3 AND market->>'user_id'=$4)
 RETURNING request_id::text,action_type,state,COALESCE(trim_scale(percentage)::text,''),
 COALESCE(trim_scale(amount)::text,''),COALESCE(currency_id,''),COALESCE(claim_status,''),
 COALESCE(claim_stage,''),COALESCE(resolution_reason,''),COALESCE(expected_resolution,''),
 COALESCE(expected_resolution_status,''),COALESCE(check_reason,''),created_at,last_checked_at,revision,dispatched,dispatched_at,post_returned_at,post_response_ok,baseline`,
			request.Store, owner, request.Site, request.Seller, request.Resource, request.RequestID,
			request.Action, percentage, amount, currency, notice.status, notice.stage, notice.updated, auth.accessCipher, baseline).Scan(
			&operation.RequestID, &operation.Action, &operation.State, &operation.Percentage,
			&operation.Amount, &operation.CurrencyID, &operation.ClaimStatus, &operation.ClaimStage,
			&operation.ResolutionReason, &operation.ExpectedResolution, &operation.ExpectedResolutionState,
			&operation.CheckReason, &operation.CreatedAt, &operation.LastCheckedAt, &operation.revision, &operation.dispatched, &operation.dispatchedAt, &operation.postReturnedAt, &operation.postResponseOK, &operation.baseline)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrReauthorizationRequired
		}
		if err != nil {
			return err
		}
		created = true
		return nil
	})
	return operation, created, err
}

// Until an action-specific provider 400 contract is verified, only the
// documented exact Model 6 refusal is definitive. No message substrings
// or message-reply classifiers may release a refund receipt.
func claimActionNoWriteRejection(status int, body []byte) string {
	if status == http.StatusForbidden && claimModel6Forbidden(body) {
		return "model6_restricted"
	}
	return ""
}

func (s *Service) postClaimAction(ctx context.Context, auth AuthorizedStore, claimID, action, percentage string) (int, []byte, error) {
	path := ""
	var payload any
	switch action {
	case "open_dispute":
		path = "/marketplace/v2/claims/" + claimID + "/actions/open-dispute"
	case "refund":
		path = "/marketplace/v2/claims/" + claimID + "/expected-resolutions/refund"
	case "partial_refund":
		path = "/marketplace/v2/claims/" + claimID + "/expected-resolutions/partial-refund"
		payload = map[string]json.Number{"percentage": json.Number(percentage)}
	default:
		return 0, nil, ErrInvalidAfterSalesFilter
	}
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiURL+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+auth.AccessToken)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := *s.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	const maxResponse = 8192
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if readErr != nil || len(raw) > maxResponse {
		return resp.StatusCode, nil, ErrOrderInvalidResponse
	}
	return resp.StatusCode, raw, nil
}

func (s *Service) updateClaimAction(ctx context.Context, owner string, target AfterSalesTarget, operation ClaimActionOperation, state, reason string, notice *marketplaceStatusNotice, resolution, expected, expectedStatus string, historySeen bool) error {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	defer cancel()
	status, stage := "", ""
	if notice != nil {
		status, stage = notice.status, notice.stage
	}
	tag, err := s.db.Exec(finish, `UPDATE app.meli_claim_actions SET state=$7,check_reason=COALESCE(NULLIF($8,''),''),
 claim_status=COALESCE(NULLIF($9,''),claim_status),claim_stage=COALESCE(NULLIF($10,''),claim_stage),
 resolution_reason=COALESCE(NULLIF($11,''),resolution_reason),
 expected_resolution=COALESCE(NULLIF($12,''),expected_resolution),
 expected_resolution_status=COALESCE(NULLIF($13,''),expected_resolution_status),
 action_history_seen=action_history_seen OR $14,last_checked_at=clock_timestamp(),updated_at=clock_timestamp(),revision=revision+1
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5
 AND request_id=$6 AND revision=$15 AND state NOT IN ('accepted','rejected')`, owner, target.Store, target.Site, target.Seller, target.Resource, operation.RequestID,
		state, reason, status, stage, resolution, expected, expectedStatus, historySeen, operation.revision)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrClaimActionUnknown
	}
	return nil
}

func (s *Service) readClaimActionHistory(ctx context.Context, auth AuthorizedStore, claimID string) ([]claimActionHistoryEntry, error) {
	var raw json.RawMessage
	status, err := s.claimActionGET(ctx, auth.AccessToken, "/marketplace/v2/claims/"+claimID+"/actions-history", &raw)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, ListingPlatformError(status)
	}
	var history []claimActionHistoryEntry
	if json.Unmarshal(raw, &history) != nil || len(history) > 256 {
		return nil, ErrOrderInvalidResponse
	}
	if history == nil {
		history = []claimActionHistoryEntry{}
	}
	return history, nil
}

func (s *Service) ExecuteClaimAction(ctx context.Context, owner string, request ClaimActionRequest) (ClaimActionOperation, error) {
	ctx = withStoreOperationScope(ctx, owner, request.Store, false)
	if !request.Confirmed || !validUUID(request.RequestID) ||
		(request.Action != "open_dispute" && request.Action != "partial_refund" && request.Action != "refund") ||
		!request.AfterSalesTarget.valid(owner, "marketplace_claims") {
		return ClaimActionOperation{}, ErrInvalidAfterSalesFilter
	}
	if !s.cfg.AfterSalesClaimActionsEnabled {
		return ClaimActionOperation{}, ErrClaimActionsDisabled
	}
	if request.Action == "partial_refund" {
		if !claimPercentageValid(request.Percentage) || !claimDecimalValid(request.Amount, false) || !regexp.MustCompile(`^[A-Z]{3,8}$`).MatchString(request.CurrencyID) {
			return ClaimActionOperation{}, ErrInvalidAfterSalesFilter
		}
	} else if request.Percentage != "" || request.Amount != "" || request.CurrencyID != "" {
		return ClaimActionOperation{}, ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	lock, err := s.lockClaimAction(ctx, request.AfterSalesTarget)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	defer releaseClaimAction(lock)
	existing, err := s.claimActionByRequest(ctx, owner, request.AfterSalesTarget, request.RequestID)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	if existing != nil {
		return claimActionReplay(*existing, request)
	}
	sealed, err := claimRequestSealed(ctx, s.db, owner, request.AfterSalesTarget, request.RequestID)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	if sealed {
		return ClaimActionOperation{}, ErrClaimActionRejected
	}
	active, err := s.latestClaimAction(ctx, owner, request.AfterSalesTarget)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	if active != nil && claimActionBlocking(active.State) {
		return ClaimActionOperation{}, ErrClaimActionUnknown
	}
	snapshot, err := s.readClaimActionSnapshot(ctx, owner, request.AfterSalesTarget)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	expected, err := s.readClaimExpectedResolutions(ctx, snapshot.auth, request.Resource)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	n := snapshot.notice
	if n.status != "opened" || !n.claim.actionsKnown {
		return ClaimActionOperation{}, ErrClaimActionUnavailable
	}
	var offer *ClaimRefundOffer
	currency := ""
	switch request.Action {
	case "open_dispute":
		if n.stage != "claim" || !claimActionHas(n.actions, "open_dispute") {
			return ClaimActionOperation{}, ErrClaimActionUnavailable
		}
	case "refund":
		if !claimActionHas(n.actions, "refund") {
			return ClaimActionOperation{}, ErrClaimActionUnavailable
		}
	case "partial_refund":
		if n.stage != "claim" || n.claim.sellerRole != "respondent" || !strings.HasPrefix(n.reason, "PDD") ||
			!claimActionHas(n.actions, "allow_partial_refund") || expectedResolutionFor(expected, "return_product", n.otherID, "pending") == nil {
			return ClaimActionOperation{}, ErrClaimActionUnavailable
		}
		var offers []ClaimRefundOffer
		currency, offers, err = s.readClaimAvailableOffers(ctx, snapshot.auth, request.Resource)
		if err != nil {
			return ClaimActionOperation{}, err
		}
		for i := range offers {
			if claimDecimalEqual(offers[i].Percentage, request.Percentage) {
				offer = &offers[i]
				break
			}
		}
		if offer == nil {
			return ClaimActionOperation{}, ErrClaimActionUnavailable
		}
		if !claimDecimalEqual(offer.Amount, request.Amount) || currency != request.CurrencyID {
			return ClaimActionOperation{}, ErrClaimActionConflict
		}
	}
	history, err := s.readClaimActionHistory(ctx, snapshot.auth, request.Resource)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	baseline := captureClaimActionBaseline(history, expected)
	operation, created, err := s.reserveClaimAction(ctx, owner, request, snapshot.auth, n, offer, currency, baseline)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	if !created {
		return claimActionReplay(operation, request)
	}
	if _, err := lock.Exec(ctx, "SELECT 1"); err != nil {
		return operation, ErrClaimActionUnknown
	}
	dispatchedAt, err := s.markClaimActionDispatched(ctx, owner, request, snapshot.auth, operation)
	if err != nil {
		return operation, err
	}
	operation.dispatchedAt = &dispatchedAt
	operation.revision++
	operation.dispatched = true
	operation.State = "verifying"
	if _, err := lock.Exec(ctx, "SELECT 1"); err != nil {
		return operation, ErrClaimActionUnknown
	}
	status, body, postErr := s.postClaimAction(ctx, snapshot.auth, request.Resource, request.Action, operation.Percentage)
	// Only the sender records transport return. Losing the advisory lock
	// never grants a recovery caller authority to mark this boundary.
	responseOK := postErr == nil && status >= 200 && status < 300
	returnedAt, err := s.recordClaimActionReturn(ctx, owner, request.AfterSalesTarget, operation, responseOK)
	if err != nil {
		return operation, ErrClaimActionUnknown
	}
	operation.revision++
	operation.postReturnedAt = &returnedAt
	operation.postResponseOK = responseOK
	rejection := ""
	if postErr == nil {
		rejection = claimActionNoWriteRejection(status, body)
	}
	if rejection != "" {
		if err := s.updateClaimAction(ctx, owner, request.AfterSalesTarget, operation, "rejected", rejection, nil, "", "", "", false); err != nil {
			return operation, ErrClaimActionUnknown
		}
		updated, err := s.readClaimActionReceipt(ctx, owner, request.AfterSalesTarget, request.RequestID)
		if err != nil || updated == nil {
			return operation, ErrClaimActionUnknown
		}
		return *updated, ErrClaimActionRestricted
	}
	readCtx, readCancel := context.WithTimeout(context.WithoutCancel(ctx), 18*time.Second)
	state, reason, notice, resolution, expectedValue, expectedStatus, seen, verifyErr := s.reconcileClaimAction(readCtx, owner, request.AfterSalesTarget, operation)
	readCancel()
	if errors.Is(verifyErr, ErrStoreOperationsPaused) {
		// The POST already happened. Keep original durable receipt and fence;
		// paused readback is not a confirmed failure or a new write permit.
		return operation, ErrClaimActionUnknown
	}
	if verifyErr != nil {
		state, reason = "unknown", "readback_failed"
	}
	if err := s.updateClaimAction(ctx, owner, request.AfterSalesTarget, operation, state, reason, notice, resolution, expectedValue, expectedStatus, seen); err != nil {
		return operation, ErrClaimActionUnknown
	}
	updated, err := s.readClaimActionReceipt(ctx, owner, request.AfterSalesTarget, request.RequestID)
	if err != nil || updated == nil {
		return operation, ErrClaimActionUnknown
	}
	return claimActionResult(*updated)
}

func (s *Service) RecheckClaimAction(ctx context.Context, owner string, target AfterSalesTarget) (ClaimActionOperation, error) {
	if !s.cfg.AfterSalesClaimActionsEnabled {
		return ClaimActionOperation{}, ErrClaimActionsDisabled
	}
	if !target.valid(owner, "marketplace_claims") {
		return ClaimActionOperation{}, ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	lock, err := s.lockClaimAction(ctx, target)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	defer releaseClaimAction(lock)
	operation, err := s.latestClaimAction(ctx, owner, target)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	if operation == nil {
		return ClaimActionOperation{}, ErrClaimActionNotFound
	}
	return s.recheckClaimActionLocked(ctx, owner, target, *operation)
}

func (s *Service) recheckClaimActionLocked(ctx context.Context, owner string, target AfterSalesTarget, operation ClaimActionOperation) (ClaimActionOperation, error) {
	if !claimActionBlocking(operation.State) {
		return claimActionResult(operation)
	}
	if operation.dispatched && (operation.dispatchedAt == nil || operation.postReturnedAt == nil) {
		// A new lock owner cannot establish that the sender has returned.
		return operation, ErrClaimActionUnknown
	}
	if !operation.dispatched {
		// CAS prevents the former owner from marking dispatch after recovery.
		if err := s.updateClaimAction(ctx, owner, target, operation, "rejected", "never_dispatched", nil, "", "", "", false); err != nil {
			return operation, ErrClaimActionUnknown
		}
	} else {
		state, reason, notice, resolution, expectedValue, expectedStatus, seen, verifyErr := s.reconcileClaimAction(ctx, owner, target, operation)
		if errors.Is(verifyErr, ErrStoreOperationsPaused) {
			return operation, verifyErr
		}
		if verifyErr != nil {
			state, reason = "unknown", "readback_failed"
		}
		if err := s.updateClaimAction(ctx, owner, target, operation, state, reason, notice, resolution, expectedValue, expectedStatus, seen); err != nil {
			return operation, ErrClaimActionUnknown
		}
	}
	updated, err := s.readClaimActionReceipt(ctx, owner, target, operation.RequestID)
	if err != nil || updated == nil {
		return operation, ErrClaimActionUnknown
	}
	return claimActionResult(*updated)
}
