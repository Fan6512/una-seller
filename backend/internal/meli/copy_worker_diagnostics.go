package meli

import (
	"context"
	"errors"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

// CopyWorkerReadiness checks the existing admission evidence, not API uptime.
// It never extends health, acquires worker ownership, or enables dispatch.
// It describes this one store and the instant observed, not a promise that
// its next command will succeed. A legacy worker has no verifiable epoch.
func (s *Service) CopyWorkerReadiness(ctx context.Context, owner, store string) (string, error) {
	if !validUUID(owner) || !validUUID(store) {
		return "", ErrListingIdentity
	}
	p := s.copyWorkerAccess
	if p == nil || !s.CopyTasksEnabled() {
		return "unverified", nil
	}
	if !p.allows(owner, store) {
		return "", ErrCopyTaskNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	// Take the shared policy lock first, then verify store ownership even for a negative result.
	if err := p.lock(ctx, tx, false, ErrCopyTasksDisabled); err != nil {
		return "", err
	}
	if err := p.lockStores(ctx, tx, owner, []string{store}, ErrCopyTaskNotFound); err != nil {
		return "", err
	}
	if err := p.lockExecution(ctx, tx, true, ErrCopyTasksDisabled); err != nil {
		// Only a verified negative is labelled. Connection/timeout/other SQL errors
		// never prove that the worker is down.
		if errors.Is(err, errCopyWorkerInactive) || errors.Is(err, copycontrol.ErrWorkerLockLost) || errors.Is(err, copycontrol.ErrWorkerEpochStale) {
			return "unready", nil
		}
		return "", err
	}
	var pending, cooling bool
	if err := tx.QueryRow(ctx, `SELECT pending_attempt_id IS NOT NULL, cooldown_until>clock_timestamp() FROM app.meli_copy_worker_epoch WHERE singleton`).Scan(&pending, &cooling); err != nil {
		return "", err
	}
	if pending {
		return "dispatch_pending", nil
	}
	if cooling {
		return "cooldown", nil
	}
	return "ready", nil
}

var ErrCopyAdmissionUnavailable = errors.New("copy admission could not be verified before enqueue")

var errCopyWorkerInactive = errors.New("copy worker has no current admission evidence")

// Logs admit only bounded known codes, never driver errors, raw credentials,
// request IDs, or provider payloads. An operator may investigate; the worker
// never reacquires a session or clears an unresolved send as a side effect.
func copyWorkerStopReason(err error) string {
	switch {
	case errors.Is(err, copycontrol.ErrWorkerLockBusy):
		return "session_busy"
	case errors.Is(err, copycontrol.ErrWorkerLockLost):
		return "session_lost"
	case errors.Is(err, copycontrol.ErrWorkerEpochStale):
		return "epoch_stale"
	case errors.Is(err, copycontrol.ErrWorkerPolicyStale):
		return "policy_or_health_changed"
	case errors.Is(err, copycontrol.ErrSessionMode), errors.Is(err, copycontrol.ErrWorkerContractClosed):
		return "contract_closed"
	case errors.Is(err, errCopyWorkerLaneUnhealthy):
		return "heartbeat_expired"
	case errors.Is(err, errCopyWorkerStepDeadline), errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, copycontrol.ErrSendPending), errors.Is(err, copycontrol.ErrSendUnknown):
		return "dispatch_unresolved"
	case errors.Is(err, ErrCopyTaskSchemaUnavailable), errors.Is(err, errCopyWorkerEpochSchema):
		return "schema_unavailable"
	default:
		return "unconfirmed"
	}
}
