package meli

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// GetCopyTaskReceipt is an observation, never a create-or-get operation. A
// scope mismatch, inaccessible store, or not-yet-visible commit gives no
// evidence that it is safe to allocate another request UUID.
func (s *Service) GetCopyTaskReceipt(ctx context.Context, owner string, in CopyTaskInput) (CopyTaskStatus, error) {
	if !s.CopyTaskLocalAPIsEnabled() {
		return CopyTaskStatus{}, ErrCopyTasksDisabled
	}
	if !validUUID(owner) || !validUUID(in.RequestID) || !validUUID(in.StoreID) || !listingID.MatchString(in.ItemID) ||
		!strings.HasPrefix(in.ItemID, in.Site) || in.Site == "" || in.Site == "CBT" || in.Logistic == "" {
		return CopyTaskStatus{}, ErrListingIdentity
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return CopyTaskStatus{}, err
	}
	defer tx.Rollback(ctx)
	if p := s.copyWorkerAccess; p != nil {
		if err := p.lock(ctx, tx, false, ErrCopyTasksDisabled); err != nil {
			return CopyTaskStatus{}, err
		}
		if err := p.lockStores(ctx, tx, owner, []string{in.StoreID}, ErrCopyTaskNotFound); err != nil {
			return CopyTaskStatus{}, err
		}
	}
	prior, err := readCopyRequest(ctx, tx, owner, in.StoreID, in.RequestID, ListingScope{Site: in.Site, Logistic: in.Logistic}, in.ItemID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrCopyRequestConflict) {
		return CopyTaskStatus{}, ErrCopyTaskNotFound
	}
	if err != nil {
		return CopyTaskStatus{}, err
	}
	return scanSingleCopyStatus(ctx, tx, owner, prior.ID)
}
