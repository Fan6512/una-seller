package meli

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ClaimActionRecovery returns an exact receipt or a committed no-dispatch
// seal. A missing receipt alone never authorizes clearing the client fence.
type ClaimActionRecovery struct {
	RequestID string                `json:"request_id"`
	Sealed    bool                  `json:"sealed"`
	Operation *ClaimActionOperation `json:"operation,omitempty"`
}

type claimSealQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func claimRequestSealed(ctx context.Context, db claimSealQuerier, owner string, target AfterSalesTarget, requestID string) (bool, error) {
	var sealed bool
	err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_claim_action_seals
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5 AND request_id=$6)`,
		owner, target.Store, target.Site, target.Seller, target.Resource, requestID).Scan(&sealed)
	return sealed, err
}

// RecoverClaimAction never issues a provider POST. A seal is durable even if
// the original HTTP request arrives late or its preflight lost its lock.
func (s *Service) RecoverClaimAction(ctx context.Context, owner string, target AfterSalesTarget, requestID string) (ClaimActionRecovery, error) {
	if !s.cfg.AfterSalesClaimActionsEnabled {
		return ClaimActionRecovery{}, ErrClaimActionsDisabled
	}
	if !target.valid(owner, "marketplace_claims") || !validUUID(requestID) {
		return ClaimActionRecovery{}, ErrInvalidAfterSalesFilter
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	lock, err := s.lockClaimAction(ctx, target)
	if err != nil {
		return ClaimActionRecovery{}, err
	}
	defer releaseClaimAction(lock)
	result := ClaimActionRecovery{RequestID: requestID}
	var exists bool
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var parent string
		err := tx.QueryRow(ctx, `SELECT parent_seller_id FROM app.meli_claim_notifications
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5 FOR UPDATE`,
			owner, target.Store, target.Site, target.Seller, target.Resource).Scan(&parent)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSiteNotAuthorized
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_claim_actions
 WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND claim_id=$5 AND request_id=$6)`,
			owner, target.Store, target.Site, target.Seller, target.Resource, requestID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO app.meli_claim_action_seals
 (owner_user_id,store_id,site_id,seller_id,claim_id,request_id) VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT DO NOTHING`, owner, target.Store, target.Site, target.Seller, target.Resource, requestID)
		return err
	})
	if err != nil {
		return ClaimActionRecovery{}, err
	}
	if !exists {
		result.Sealed = true
		return result, nil
	}
	operation, err := s.claimActionByRequest(ctx, owner, target, requestID)
	if err != nil || operation == nil {
		return ClaimActionRecovery{}, ErrClaimActionUnknown
	}
	checked, err := s.recheckClaimActionLocked(ctx, owner, target, *operation)
	if err != nil && !errors.Is(err, ErrClaimActionUnknown) && !errors.Is(err, ErrClaimActionRejected) && !errors.Is(err, ErrStoreOperationsPaused) {
		return ClaimActionRecovery{}, err
	}
	if checked.RequestID != requestID {
		return ClaimActionRecovery{}, ErrClaimActionUnknown
	}
	stored, err := s.readClaimActionReceipt(ctx, owner, target, requestID)
	if err != nil || stored == nil {
		return ClaimActionRecovery{}, ErrClaimActionUnknown
	}
	result.Operation = stored
	return result, nil
}
