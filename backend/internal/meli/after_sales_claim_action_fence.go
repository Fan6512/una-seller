package meli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
)

func claimPercentageValid(value string) bool {
	if !claimDecimalValid(value, false) {
		return false
	}
	r, _ := new(big.Rat).SetString(value)
	return r.Cmp(big.NewRat(100, 1)) < 0
}

// Serialize preflight, dispatch and reconciliation across processes. The
// transaction-scoped lock is released on rollback or connection loss. Durable
// dispatch marking and CAS continue to fence ambiguous outcomes after lock loss.
func (s *Service) lockClaimAction(ctx context.Context, target AfterSalesTarget) (pgx.Tx, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	var locked bool
	err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('una-seller:claim-action:' || $1 || ':' || $2 || ':' || $3,0))`, target.Site, target.Seller, target.Resource).Scan(&locked)
	if err != nil || !locked {
		releaseClaimAction(tx)
		if err != nil {
			return nil, err
		}
		return nil, ErrClaimActionUnknown
	}
	return tx, nil
}

func releaseClaimAction(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_ = tx.Rollback(ctx)
}

func claimActionResult(operation ClaimActionOperation) (ClaimActionOperation, error) {
	switch operation.State {
	case "reserved", "verifying", "unknown":
		return operation, ErrClaimActionUnknown
	case "rejected":
		return operation, ErrClaimActionRejected
	default:
		return operation, nil
	}
}

func claimActionReplay(operation ClaimActionOperation, request ClaimActionRequest) (ClaimActionOperation, error) {
	if operation.Action != request.Action || (operation.Action == "partial_refund" &&
		(!claimDecimalEqual(operation.Percentage, request.Percentage) || !claimDecimalEqual(operation.Amount, request.Amount) || operation.CurrencyID != request.CurrencyID)) {
		return ClaimActionOperation{}, ErrClaimActionConflict
	}
	return claimActionResult(operation)
}

func (s *Service) markClaimActionDispatched(ctx context.Context, owner string, request ClaimActionRequest, auth AuthorizedStore, operation ClaimActionOperation) (time.Time, error) {
	var dispatchedAt time.Time
	err := s.db.QueryRow(ctx, `UPDATE app.meli_claim_actions a SET dispatched=true,dispatched_at=clock_timestamp(),revision=revision+1,state='verifying',updated_at=clock_timestamp()
 WHERE a.owner_user_id=$1 AND a.store_id=$2 AND a.site_id=$3 AND a.seller_id=$4 AND a.claim_id=$5
 AND a.request_id=$6 AND a.revision=$7 AND a.state='reserved' AND NOT a.dispatched
 AND EXISTS (SELECT 1 FROM app.meli_store_connections c WHERE c.id=a.store_id AND c.owner_user_id=a.owner_user_id
 AND c.status='connected' AND c.marketplaces_status='verified' AND c.seller_id=$8 AND c.access_token_ciphertext=$9
 AND c.access_token_expires_at>now() AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) AS market
 WHERE market->>'site_id'=a.site_id AND market->>'user_id'=a.seller_id)) RETURNING dispatched_at`,
		owner, request.Store, request.Site, request.Seller, request.Resource, request.RequestID, operation.revision, auth.SellerID, auth.accessCipher).Scan(&dispatchedAt)
	if err != nil {
		return time.Time{}, ErrClaimActionUnknown
	}
	return dispatchedAt, nil
}

func (s *Service) recordClaimActionReturn(ctx context.Context, owner string, target AfterSalesTarget, operation ClaimActionOperation, responseOK bool) (time.Time, error) {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	defer cancel()
	var returnedAt time.Time
	err := s.db.QueryRow(finish, `UPDATE app.meli_claim_actions SET post_returned_at=clock_timestamp(),
 post_response_ok=$8,revision=revision+1,updated_at=clock_timestamp()
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5
 AND request_id=$6 AND revision=$7 AND state='verifying' AND dispatched AND post_returned_at IS NULL
 RETURNING post_returned_at`, owner, target.Store, target.Site, target.Seller, target.Resource,
		operation.RequestID, operation.revision, responseOK).Scan(&returnedAt)
	if err != nil {
		return time.Time{}, ErrClaimActionUnknown
	}
	return returnedAt, nil
}

type claimActionBaseline struct {
	History  map[string]bool `json:"history"`
	Expected map[string]bool `json:"expected"`
}

func claimEvidenceKey(value any) string {
	raw, _ := json.Marshal(value)
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func claimHistoryKey(entry claimActionHistoryEntry) string {
	return claimEvidenceKey([]string{entry.ActionName, entry.PlayerRole, entry.DateCreated.UTC().Format(time.RFC3339Nano)})
}

func claimExpectedKey(item claimExpectedResolution) string {
	return claimEvidenceKey([]string{item.PlayerRole, item.UserID.String(), item.ExpectedResolution, item.DateCreated.UTC().Format(time.RFC3339Nano)})
}

func captureClaimActionBaseline(history []claimActionHistoryEntry, expected []claimExpectedResolution) []byte {
	b := claimActionBaseline{History: map[string]bool{}, Expected: map[string]bool{}}
	for _, entry := range history {
		b.History[claimHistoryKey(entry)] = true
	}
	for _, item := range expected {
		b.Expected[claimExpectedKey(item)] = true
	}
	raw, _ := json.Marshal(b)
	return raw
}

func claimActionHistorySeen(history []claimActionHistoryEntry, action, sellerRole string, createdAt time.Time, baseline claimActionBaseline) bool {
	want := action
	if action == "partial_refund" {
		want = "allow_partial_refund"
	}
	count := 0
	for _, entry := range history {
		if (entry.ActionName == want || (action == "partial_refund" && entry.ActionName == "partial_refund")) && entry.PlayerRole == sellerRole &&
			!entry.DateCreated.IsZero() && !entry.DateCreated.Before(createdAt) && !entry.DateCreated.After(time.Now().Add(2*time.Second)) && !baseline.History[claimHistoryKey(entry)] {
			count++
		}
	}
	return count == 1
}

func claimOfferCurrencyMatches(value, currency string) bool {
	return value == currency || (currency == "USD" && value == "US$")
}

func (s *Service) reconcileClaimAction(ctx context.Context, owner string, target AfterSalesTarget, operation ClaimActionOperation) (string, string, *marketplaceStatusNotice, string, string, string, bool, error) {
	ctx = withStoreOperationScope(ctx, owner, target.Store, false)
	if operation.dispatchedAt == nil || operation.postReturnedAt == nil {
		return "unknown", "sender_return_unproven", nil, "", "", "", false, nil
	}
	snapshot, err := s.readClaimActionSnapshotFor(ctx, owner, target, storeSafeRead)
	if err != nil {
		return "unknown", "claim_readback_failed", nil, "", "", "", false, err
	}
	n := snapshot.notice
	// Final claim outcome is not proof of action-history attribution.
	if n.status == "closed" {
		if operation.Action == "refund" && (snapshot.resolution == "payment_refunded" || snapshot.resolution == "reimbursed") {
			return "accepted", "claim_outcome_confirmed_not_attributed", &n, snapshot.resolution, "", "", false, nil
		}
		if snapshot.resolution != "" && !(operation.Action == "partial_refund" && snapshot.resolution == "partial_refunded") {
			return "rejected", "claim_closed_without_matching_resolution", &n, snapshot.resolution, "", "", false, nil
		}
	}
	var baseline claimActionBaseline
	if json.Unmarshal(operation.baseline, &baseline) != nil || baseline.History == nil || baseline.Expected == nil {
		return "unknown", "missing_operation_baseline", &n, snapshot.resolution, "", "", false, nil
	}
	expected, err := s.readClaimExpectedResolutions(ctx, snapshot.auth, target.Resource)
	if err != nil {
		return "unknown", "expected_resolution_readback_failed", &n, snapshot.resolution, "", "", false, err
	}
	history, err := s.readClaimActionHistory(ctx, snapshot.auth, target.Resource)
	if err != nil {
		return "unknown", "action_history_readback_failed", &n, snapshot.resolution, "", "", false, err
	}
	seen := claimActionHistorySeen(history, operation.Action, n.claim.sellerRole, *operation.dispatchedAt, baseline)
	matchedExpected, expectedStatus := "", ""
	for _, item := range expected {
		if item.DateCreated.IsZero() || item.DateCreated.Before(*operation.dispatchedAt) || item.DateCreated.After(time.Now().Add(2*time.Second)) || baseline.Expected[claimExpectedKey(item)] {
			continue
		}
		match := false
		switch operation.Action {
		case "refund":
			match = item.ExpectedResolution == "refund" &&
				((item.PlayerRole == n.claim.sellerRole && item.UserID.String() == n.sourceSeller) ||
					(item.PlayerRole == n.claim.otherRole && item.UserID.String() == n.otherID))
		case "partial_refund":
			match = item.ExpectedResolution == "partial_refund" && item.PlayerRole == n.claim.sellerRole && item.UserID.String() == n.sourceSeller &&
				claimDecimalEqual(expectedResolutionDetail(&item, "percentage"), operation.Percentage) &&
				claimDecimalEqual(expectedResolutionDetail(&item, "seller_amount"), operation.Amount) &&
				claimOfferCurrencyMatches(expectedResolutionDetail(&item, "seller_currency"), operation.CurrencyID)
		}
		if match {
			if matchedExpected != "" {
				return "unknown", "ambiguous_expected_resolution", &n, snapshot.resolution, "", "", seen, nil
			}
			matchedExpected, expectedStatus = item.ExpectedResolution, item.Status
		}
	}
	if n.status == "closed" {
		if operation.Action == "partial_refund" && snapshot.resolution == "partial_refunded" && seen && expectedStatus == "accepted" {
			return "accepted", "", &n, snapshot.resolution, matchedExpected, expectedStatus, seen, nil
		}
		return "unknown", "closed_claim_evidence_incomplete", &n, snapshot.resolution, matchedExpected, expectedStatus, seen, nil
	}
	if n.status != "opened" || !seen {
		return "unknown", "platform_outcome_not_observed", &n, snapshot.resolution, matchedExpected, expectedStatus, seen, nil
	}
	switch operation.Action {
	case "open_dispute":
		if n.stage == "dispute" {
			if !operation.postResponseOK {
				return "unknown", "ambiguous_transport_mediation", &n, snapshot.resolution, "", "", true, nil
			}
			return "accepted", "", &n, snapshot.resolution, "", "", true, nil
		}
		return "submitted", "mediation_transition_pending", &n, snapshot.resolution, "", "", true, nil
	case "refund":
		if expectedStatus == "rejected" {
			if !operation.postResponseOK {
				return "unknown", "ambiguous_transport_refund_rejection", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
			}
			return "rejected", "refund_resolution_rejected", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
		}
		return "submitted", "refund_action_observed", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
	case "partial_refund":
		if expectedStatus == "rejected" {
			if !operation.postResponseOK {
				return "unknown", "ambiguous_transport_partial_rejection", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
			}
			return "rejected", "partial_refund_offer_rejected", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
		}
		if expectedStatus == "pending" || expectedStatus == "accepted" {
			return "submitted", "partial_refund_offer_pending", &n, snapshot.resolution, matchedExpected, expectedStatus, true, nil
		}
	}
	return "unknown", "platform_outcome_not_observed", &n, snapshot.resolution, matchedExpected, expectedStatus, seen, nil
}
