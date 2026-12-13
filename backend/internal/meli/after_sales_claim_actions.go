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
}

type ClaimActionOptions struct {
	ClaimStatus      string                `json:"claim_status"`
	Stage            string                `json:"stage"`
	ClaimType        string                `json:"claim_type"`
	ReasonCode       string                `json:"reason_code"`
	ResolutionReason string                `json:"resolution_reason,omitempty"`
	AllowedActions   []string              `json:"allowed_actions"`
	CurrencyID       string                `json:"currency_id,omitempty"`
	Offers           []ClaimRefundOffer     `json:"available_offers,omitempty"`
	CanOpenDispute   bool                  `json:"can_open_dispute"`
	CanPartialRefund bool                  `json:"can_partial_refund"`
	CanRefund        bool                  `json:"can_refund"`
	Operation        *ClaimActionOperation `json:"operation,omitempty"`
}

type ClaimActionRequest struct {
	AfterSalesTarget
	Action     string      `json:"action"`
	RequestID  string      `json:"request_id"`
	Percentage string      `json:"percentage,omitempty"`
	Confirmed  bool        `json:"confirmed"`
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

func (s *Service) readClaimActionSnapshot(ctx context.Context, owner string, target AfterSalesTarget) (claimActionSnapshot, error) {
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
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/v2/claims/"+target.Resource, &raw)
	if err != nil {
		return claimActionSnapshot{}, err
	}
	if status == http.StatusForbidden && claimModel6Forbidden(raw) {
		return claimActionSnapshot{}, ErrClaimActionRestricted
	}
	if status != http.StatusOK {
		return claimActionSnapshot{}, ListingPlatformError(status)
	}
	notice, err := decodeMarketplaceStatusNotice(raw, job, auth, time.Now().UTC())
	if err != nil || notice.seller != target.Seller || notice.site != target.Site || notice.claim.sellerRoleCount != 1 {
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
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/v2/claims/"+claimID+"/expected-resolutions", &raw)
	if err != nil {
		return nil, err
	}
	if status == http.StatusForbidden && claimModel6Forbidden(raw) {
		return nil, ErrClaimActionRestricted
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
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/v2/claims/"+claimID+"/partial-refund/available-offers", &raw)
	if err != nil {
		return "", nil, err
	}
	if status == http.StatusForbidden && claimModel6Forbidden(raw) {
		return "", nil, ErrClaimActionRestricted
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
		if !claimDecimalValid(amount, false) || !claimDecimalValid(percentage, false) ||
			claimDecimalEqual(percentage, "100") || seen[percentage] {
			return "", nil, ErrOrderInvalidResponse
		}
		seen[percentage] = true
		offers = append(offers, ClaimRefundOffer{Amount: amount, Percentage: percentage})
	}
	return response.CurrencyID, offers, nil
}

func expectedResolutionFor(resolutions []claimExpectedResolution, value, userID, status string) *claimExpectedResolution {
	for i := range resolutions {
		item := &resolutions[i]
		if item.ExpectedResolution == value && item.Status == status &&
			(userID == "" || item.UserID.String() == userID) {
			return item
		}
	}
	return nil
}

func expectedResolutionDetail(item *claimExpectedResolution, key string) string {
	if item == nil {
		return ""
	}
	for _, detail := range item.Details {
		if detail.Key == key {
			return detail.Value
		}
	}
	return ""
}

func (s *Service) ClaimActionOptions(ctx context.Context, owner string, target AfterSalesTarget) (ClaimActionOptions, error) {
	if !s.cfg.AfterSalesClaimActionsEnabled {
		return ClaimActionOptions{}, ErrClaimActionsDisabled
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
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
	operation, err := s.latestClaimAction(ctx, owner, target)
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
	if n.status == "opened" && n.stage == "claim" && strings.HasPrefix(n.reason, "PDD") &&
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
 COALESCE(expected_resolution_status,''),COALESCE(check_reason,''),created_at,last_checked_at
 FROM app.meli_claim_actions WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3
 AND seller_id=$4 AND claim_id=$5 ORDER BY created_at DESC LIMIT 1`,
		owner, target.Store, target.Site, target.Seller, target.Resource).Scan(
		&operation.RequestID, &operation.Action, &operation.State, &operation.Percentage,
		&operation.Amount, &operation.CurrencyID, &operation.ClaimStatus, &operation.ClaimStage,
		&operation.ResolutionReason, &operation.ExpectedResolution, &operation.ExpectedResolutionState,
		&operation.CheckReason, &operation.CreatedAt, &operation.LastCheckedAt)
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
 COALESCE(expected_resolution_status,''),COALESCE(check_reason,''),created_at,last_checked_at
 FROM app.meli_claim_actions WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3
 AND seller_id=$4 AND claim_id=$5 AND request_id=$6`,
		owner, target.Store, target.Site, target.Seller, target.Resource, requestID).Scan(
		&operation.RequestID, &operation.Action, &operation.State, &operation.Percentage,
		&operation.Amount, &operation.CurrencyID, &operation.ClaimStatus, &operation.ClaimStage,
		&operation.ResolutionReason, &operation.ExpectedResolution, &operation.ExpectedResolutionState,
		&operation.CheckReason, &operation.CreatedAt, &operation.LastCheckedAt)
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

func (s *Service) reserveClaimAction(ctx context.Context, owner string, request ClaimActionRequest, auth AuthorizedStore, notice marketplaceStatusNotice, offer *ClaimRefundOffer, currency string) (ClaimActionOperation, bool, error) {
	var operation ClaimActionOperation
	created := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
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
 COALESCE(expected_resolution_status,''),COALESCE(check_reason,''),created_at,last_checked_at
 FROM app.meli_claim_actions WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3
 AND seller_id=$4 AND claim_id=$5 AND request_id=$6 FOR UPDATE`,
			owner, request.Store, request.Site, request.Seller, request.Resource, request.RequestID).Scan(
			&operation.RequestID, &operation.Action, &operation.State, &operation.Percentage,
			&operation.Amount, &operation.CurrencyID, &operation.ClaimStatus, &operation.ClaimStage,
			&operation.ResolutionReason, &operation.ExpectedResolution, &operation.ExpectedResolutionState,
			&operation.CheckReason, &operation.CreatedAt, &operation.LastCheckedAt)
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_claim_actions
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5
 AND state IN ('reserved','verifying','unknown','submitted'))`,
			owner, request.Store, request.Site, request.Seller, request.Resource).Scan(&active); err != nil {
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
  percentage,amount,currency_id,claim_status,claim_stage,source_last_updated)
 SELECT id,owner_user_id,$3,$4,$5,$6,$7,'reserved',
        NULLIF($8,'')::numeric,NULLIF($9,'')::numeric,$10,$11,$12,$13
 FROM app.meli_store_connections
 WHERE id=$1 AND owner_user_id=$2 AND access_token_ciphertext=$14
   AND access_token_expires_at>now()
 RETURNING request_id::text,action_type,state,COALESCE(trim_scale(percentage)::text,''),
 COALESCE(trim_scale(amount)::text,''),COALESCE(currency_id,''),COALESCE(claim_status,''),
 COALESCE(claim_stage,''),COALESCE(resolution_reason,''),COALESCE(expected_resolution,''),
 COALESCE(expected_resolution_status,''),COALESCE(check_reason,''),created_at,last_checked_at`,
			request.Store, owner, request.Site, request.Seller, request.Resource, request.RequestID,
			request.Action, percentage, amount, currency, notice.status, notice.stage, notice.updated, auth.accessCipher).Scan(
			&operation.RequestID, &operation.Action, &operation.State, &operation.Percentage,
			&operation.Amount, &operation.CurrencyID, &operation.ClaimStatus, &operation.ClaimStage,
			&operation.ResolutionReason, &operation.ExpectedResolution, &operation.ExpectedResolutionState,
			&operation.CheckReason, &operation.CreatedAt, &operation.LastCheckedAt)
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

func claimActionNoWriteRejection(status int, body []byte) string {
	if reason := claimActionNoWriteRejection(status, body); reason != "" {
		return reason
	}
	if status != http.StatusBadRequest {
		return ""
	}
	var response struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &response) != nil || response.Error != "bad_request_error" {
		return ""
	}
	if strings.Contains(response.Message, "not a valid percentage") ||
		strings.Contains(response.Message, "Action allow_partial_refund not available") ||
		strings.Contains(response.Message, "Action refund not available") ||
		strings.Contains(response.Message, "Action open_dispute not available") {
		return "platform_action_rejected"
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

func (s *Service) updateClaimAction(ctx context.Context, owner string, target AfterSalesTarget, requestID, state, reason string, notice *marketplaceStatusNotice, resolution, expected, expectedStatus string, historySeen bool) error {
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
 action_history_seen=action_history_seen OR $14,last_checked_at=now(),updated_at=now()
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5
 AND request_id=$6`, owner, target.Store, target.Site, target.Seller, target.Resource, requestID,
		state, reason, status, stage, resolution, expected, expectedStatus, historySeen)
	if err != nil || tag.RowsAffected() != 1 {
		return ErrClaimActionUnknown
	}
	return nil
}

func (s *Service) readClaimActionHistory(ctx context.Context, auth AuthorizedStore, claimID string) ([]claimActionHistoryEntry, error) {
	var raw json.RawMessage
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/v2/claims/"+claimID+"/actions-history", &raw)
	if err != nil {
		return nil, err
	}
	if status == http.StatusForbidden && claimModel6Forbidden(raw) {
		return nil, ErrClaimActionRestricted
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

func claimActionHistorySeen(history []claimActionHistoryEntry, action, sellerRole string, createdAt time.Time) bool {
	want := action
	partialAlternative := action == "partial_refund"
	if partialAlternative {
		want = "allow_partial_refund"
	}
	for _, entry := range history {
		if (entry.ActionName == want || (partialAlternative && entry.ActionName == "partial_refund")) && entry.PlayerRole == sellerRole &&
			!entry.DateCreated.IsZero() && !entry.DateCreated.Before(createdAt.Add(-2*time.Second)) {
			return true
		}
	}
	return false
}

func (s *Service) reconcileClaimAction(ctx context.Context, owner string, target AfterSalesTarget, operation ClaimActionOperation) (string, string, *marketplaceStatusNotice, string, string, string, bool, error) {
	snapshot, err := s.readClaimActionSnapshot(ctx, owner, target)
	if err != nil {
		return "unknown", "claim_readback_failed", nil, "", "", "", false, err
	}
	n := snapshot.notice

	// A closed claim with a final platform resolution is authoritative; it
	// does not depend on the optional action-history read.
	if n.status == "closed" {
		if operation.Action == "refund" && (snapshot.resolution == "payment_refunded" || snapshot.resolution == "reimbursed") {
			return "accepted", "", &n, snapshot.resolution, "refund", "accepted", true, nil
		}
		if operation.Action == "partial_refund" && snapshot.resolution == "partial_refunded" {
			return "accepted", "", &n, snapshot.resolution, "partial_refund", "accepted", true, nil
		}
	}

	expected, err := s.readClaimExpectedResolutions(ctx, snapshot.auth, target.Resource)
	if err != nil {
		return "unknown", "expected_resolution_readback_failed", &n, snapshot.resolution, "", "", false, err
	}
	history, historyErr := s.readClaimActionHistory(ctx, snapshot.auth, target.Resource)
	if historyErr != nil {
		history = []claimActionHistoryEntry{}
	}
	seen := claimActionHistorySeen(history, operation.Action, n.claim.sellerRole, operation.CreatedAt)
	matchedExpected, expectedStatus := "", ""
	if operation.Action == "partial_refund" {
		for i := range expected {
			item := &expected[i]
			if item.ExpectedResolution != "partial_refund" || item.UserID.String() != n.sourceSeller ||
				item.DateCreated.IsZero() || item.DateCreated.Before(operation.CreatedAt.Add(-2*time.Second)) {
				continue
			}
			percentage := expectedResolutionDetail(item, "percentage")
			if percentage != "" && claimDecimalEqual(percentage, operation.Percentage) {
				matchedExpected, expectedStatus = item.ExpectedResolution, item.Status
				break
			}
		}
	}
	if operation.Action == "refund" {
		// Refund expectations can be attributed to the buyer; action history
		// is required to tie a pending expectation to this seller POST.
		for i := range expected {
			item := &expected[i]
			if item.ExpectedResolution == "refund" && (item.Status == "pending" || item.Status == "rejected") {
				matchedExpected, expectedStatus = item.ExpectedResolution, item.Status
				break
			}
		}
	}
	switch operation.Action {
	case "open_dispute":
		if n.status == "opened" && n.stage == "dispute" && seen {
			return "accepted", "", &n, snapshot.resolution, "", "", true, nil
		}
		if seen {
			return "submitted", "mediation_transition_pending", &n, snapshot.resolution, "", "", true, nil
		}
	case "refund":
		if seen && matchedExpected == "refund" && expectedStatus == "pending" {
			return "submitted", "refund_resolution_pending", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
		}
		if seen && matchedExpected == "refund" && expectedStatus == "rejected" {
			return "rejected", "refund_resolution_rejected", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
		}
		if seen {
			return "submitted", "refund_action_observed", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
		}
	case "partial_refund":
		if matchedExpected == "partial_refund" && expectedStatus == "pending" {
			return "submitted", "partial_refund_offer_pending", &n, snapshot.resolution, matchedExpected, expectedStatus, historyErr == nil, nil
		}
		if matchedExpected == "partial_refund" && expectedStatus == "rejected" {
			return "rejected", "partial_refund_offer_rejected", &n, snapshot.resolution, matchedExpected, expectedStatus, historyErr == nil, nil
		}
		if seen {
			return "submitted", "partial_refund_action_observed", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
		}
	}
	if n.status == "closed" && snapshot.resolution != "" {
		return "rejected", "claim_closed_without_matching_refund", &n, snapshot.resolution, matchedExpected, expectedStatus, seen, nil
	}
	if historyErr != nil {
		return "unknown", "action_history_readback_failed", &n, snapshot.resolution, matchedExpected, expectedStatus, false, historyErr
	}
	return "unknown", "platform_outcome_not_observed", &n, snapshot.resolution, matchedExpected, expectedStatus, seen, nil
}

func (s *Service) ExecuteClaimAction(ctx context.Context, owner string, request ClaimActionRequest) (ClaimActionOperation, error) {
	if !request.Confirmed || !validUUID(request.RequestID) ||
		(request.Action != "open_dispute" && request.Action != "partial_refund" && request.Action != "refund") {
		return ClaimActionOperation{}, ErrInvalidAfterSalesFilter
	}
	if !s.cfg.AfterSalesClaimActionsEnabled {
		return ClaimActionOperation{}, ErrClaimActionsDisabled
	}
	if !request.AfterSalesTarget.valid(owner, "marketplace_claims") {
		return ClaimActionOperation{}, ErrInvalidAfterSalesFilter
	}
	if request.Action != "partial_refund" && request.Percentage != "" {
		return ClaimActionOperation{}, ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	existing, err := s.claimActionByRequest(ctx, owner, request.AfterSalesTarget, request.RequestID)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	if existing != nil {
		switch existing.State {
		case "unknown", "reserved", "verifying":
			return *existing, ErrClaimActionUnknown
		case "rejected":
			return *existing, ErrClaimActionRejected
		default:
			return *existing, nil
		}
	}
	snapshot, err := s.readClaimActionSnapshot(ctx, owner, request.AfterSalesTarget)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	expected, err := s.readClaimExpectedResolutions(ctx, snapshot.auth, request.Resource)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	snapshot.expected = expected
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
		returnProduct := expectedResolutionFor(expected, "return_product", n.otherID, "pending")
		if n.stage != "claim" || !strings.HasPrefix(n.reason, "PDD") ||
			!claimActionHas(n.actions, "allow_partial_refund") || returnProduct == nil {
			return ClaimActionOperation{}, ErrClaimActionUnavailable
		}
		if !claimDecimalValid(request.Percentage, false) || claimDecimalEqual(request.Percentage, "100") {
			return ClaimActionOperation{}, ErrInvalidAfterSalesFilter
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
	}
	operation, created, err := s.reserveClaimAction(ctx, owner, request, snapshot.auth, n, offer, currency)
	if err != nil {
		if errors.Is(err, ErrReplyUnknown) {
			return ClaimActionOperation{}, ErrClaimActionUnknown
		}
		return ClaimActionOperation{}, err
	}
	if !created {
		return operation, nil
	}
	status, body, postErr := s.postClaimAction(ctx, snapshot.auth, request.Resource, request.Action, operation.Percentage)
	if postErr != nil {
		// The write may have reached Mercado Libre even when the transport
		// failed. Immediately perform GET-only reconciliation with a fresh,
		// bounded context; never repeat the POST.
		readCtx, readCancel := context.WithTimeout(context.WithoutCancel(ctx), 18*time.Second)
		state, reason, notice, resolution, expectedValue, expectedStatus, seen, verifyErr := s.reconcileClaimAction(readCtx, owner, request.AfterSalesTarget, operation)
		readCancel()
		if verifyErr != nil {
			state, reason = "unknown", "post_transport_readback_failed"
		}
		if err := s.updateClaimAction(ctx, owner, request.AfterSalesTarget, request.RequestID, state, reason, notice, resolution, expectedValue, expectedStatus, seen); err != nil {
			return operation, ErrClaimActionUnknown
		}
		updated, err := s.readClaimActionReceipt(ctx, owner, request.AfterSalesTarget, request.RequestID)
		if err == nil && updated != nil {
			operation = *updated
		}
		if state == "rejected" {
			return operation, ErrClaimActionRejected
		}
		if state == "unknown" {
			return operation, ErrClaimActionUnknown
		}
		return operation, nil
	}
	if status == http.StatusForbidden && claimModel6Forbidden(body) {
		_ = s.updateClaimAction(ctx, owner, request.AfterSalesTarget, request.RequestID, "rejected", "model6_restricted", nil, "", "", "", false)
		return operation, ErrClaimActionRestricted
	}
	if reason := claimActionNoWriteRejection(status, body); reason != "" {
		_ = s.updateClaimAction(ctx, owner, request.AfterSalesTarget, request.RequestID, "rejected", reason, nil, "", "", "", false)
		return operation, ErrClaimActionRejected
	}
	_ = s.updateClaimAction(ctx, owner, request.AfterSalesTarget, request.RequestID, "verifying", "post_response_received", nil, "", "", "", false)
	state, reason, notice, resolution, expectedValue, expectedStatus, seen, verifyErr := s.reconcileClaimAction(ctx, owner, request.AfterSalesTarget, operation)
	if verifyErr != nil && state != "unknown" {
		state, reason = "unknown", "readback_failed"
	}
	if err := s.updateClaimAction(ctx, owner, request.AfterSalesTarget, request.RequestID, state, reason, notice, resolution, expectedValue, expectedStatus, seen); err != nil {
		return operation, ErrClaimActionUnknown
	}
	updated, err := s.claimActionByRequest(context.WithoutCancel(ctx), owner, request.AfterSalesTarget, request.RequestID)
	if err == nil && updated != nil {
		operation = *updated
	}
	switch state {
	case "unknown":
		return operation, ErrClaimActionUnknown
	case "rejected":
		return operation, ErrClaimActionRejected
	default:
		return operation, nil
	}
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
	operation, err := s.latestClaimAction(ctx, owner, target)
	if err != nil {
		return ClaimActionOperation{}, err
	}
	if operation == nil || !claimActionBlocking(operation.State) {
		return ClaimActionOperation{}, ErrClaimActionNotFound
	}
	state, reason, notice, resolution, expectedValue, expectedStatus, seen, verifyErr := s.reconcileClaimAction(ctx, owner, target, *operation)
	if verifyErr != nil {
		state, reason = "unknown", "readback_failed"
	}
	if err := s.updateClaimAction(ctx, owner, target, operation.RequestID, state, reason, notice, resolution, expectedValue, expectedStatus, seen); err != nil {
		return ClaimActionOperation{}, ErrClaimActionUnknown
	}
	updated, err := s.readClaimActionReceipt(ctx, owner, target, operation.RequestID)
	if err != nil || updated == nil {
		return ClaimActionOperation{}, ErrClaimActionUnknown
	}
	switch state {
	case "unknown":
		return *updated, ErrClaimActionUnknown
	case "rejected":
		return *updated, ErrClaimActionRejected
	default:
		return *updated, nil
	}
}
