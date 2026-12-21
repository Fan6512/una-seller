package notifications

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// D1Worker is the isolated minimal safe worker lifecycle. It reuses the B1B
// claim/finish/retry transaction contract (operation identity, lease, job
// generation, authorization revision, proof reservation and ledger delta) and
// runs the real business Prepare/Apply outside/inside that contract. It is not
// registered in production startup and never touches the live Worker.
type D1Worker struct {
	inbox      PostgresInbox
	appID      string
	instanceID string
	handlers   map[string]Prepare
	topics     []string
}

type D1WorkerResult struct {
	Status          string // none, finished, superseded, retried, unknown, claim_denied
	ClaimOpID       string
	FinishOpID      string
	RetryOpID       string
	ClaimStartedAt  time.Time
	FinishStartedAt time.Time
	RetryStartedAt  time.Time
	Claim           B1BClaimResult
	Finish          B1BFinishResult
	Retry           B1BRetryResult
	Err             error
}

func NewD1Worker(inbox PostgresInbox, appID, instanceID string, handlers map[string]Prepare) *D1Worker {
	w := &D1Worker{inbox: inbox, appID: appID, instanceID: instanceID, handlers: make(map[string]Prepare)}
	for _, topic := range []string{"marketplace_orders", "marketplace_shipments", "marketplace_questions",
		"marketplace_messages", "marketplace_claims", "marketplace_items"} {
		if prepare := handlers[topic]; prepare != nil {
			w.handlers[topic] = prepare
			w.topics = append(w.topics, topic)
		}
	}
	sort.Strings(w.topics)
	return w
}

// RunOnce claims one job with a pre-generated operation identity, performs the
// external read outside the transaction, then finishes through the single
// fenced writer. An UNKNOWN commit is never retried blindly.
func (w *D1Worker) RunOnce(ctx context.Context, expectedAuth int64) D1WorkerResult {
	var result D1WorkerResult
	if len(w.topics) == 0 {
		result.Status = "none"
		return result
	}
	claimOp := d1NewUUID()
	result.ClaimOpID, result.ClaimStartedAt = claimOp, time.Now().UTC()
	claim := w.inbox.B1BClaim(ctx, B1BClaimRequest{
		OpID: claimOp, AppID: w.appID, Topics: w.topics, ExpectedAuthRevision: expectedAuth,
	})
	result.Claim = claim
	if claim.State != B1BCommitted {
		if claim.State == B1BCommitUnknown {
			result.Status = "unknown"
		} else {
			result.Status = "claim_denied"
		}
		result.Err = claim.Err
		return result
	}
	if claim.Status == "none" {
		result.Status = "none"
		return result
	}
	if claim.Status != "claimed" {
		result.Status = "claim_" + claim.Status
		return result
	}
	job := Job{ID: claim.JobID, StoreID: claim.StoreID, OwnerID: claim.OwnerID,
		ParentSellerID: claim.ParentID, ApplicationID: claim.AppID, NotificationUserID: claim.ChildID,
		Topic: claim.Topic, ResourceID: claim.ResourceID, generation: claim.Generation,
		attempts: claim.Attempts, leaseToken: claim.LeaseToken}
	workCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resource, prepareErr := w.handlers[job.Topic](workCtx, job)
	if prepareErr == nil {
		if resource.Topic != job.Topic || resource.ResourceID != job.ResourceID ||
			!idPattern.MatchString(resource.SellerID) || !ValidResourceID(job.Topic, resource.ResourceID) || resource.Apply == nil {
			prepareErr = ErrScope
		}
	}
	if prepareErr == nil {
		result.FinishOpID, result.FinishStartedAt = d1NewUUID(), time.Now().UTC()
		finish := w.inbox.B1BFinish(workCtx, B1BFinishRequest{
			VerifiedSellerID: resource.SellerID,
			B1BLeaseRequest: B1BLeaseRequest{
				OpID: result.FinishOpID, JobID: claim.JobID, LeaseToken: claim.LeaseToken,
				BucketID: claim.BucketID, BucketEpoch: claim.Epoch, Scope: B1BScope{
					StoreID: claim.StoreID, OwnerID: claim.OwnerID, ParentID: claim.ParentID,
					ChildID: claim.ChildID, ApplicationID: claim.AppID},
				ClaimedGeneration: claim.Generation, ExpectedAuthRevision: claim.AuthRevision,
			},
			Apply: func(ctx context.Context, tx pgx.Tx) error { return resource.Apply(ctx, struct{ LocalWriter }{tx}) },
		})
		result.Finish = finish
		switch finish.State {
		case B1BCommitted:
			result.Status = finish.Status
			return result
		case B1BCommitUnknown:
			// Preserve UNKNOWN: never issue an ordinary retry.
			result.Status = "unknown"
			result.Err = finish.Err
			return result
		case B1BConfirmedRollback:
			if finish.Err == nil {
				result.Status = "unknown"
				return result
			}
			prepareErr = finish.Err
		}
	}
	// Only a confirmed rollback reaches retry, and only for policy-classified
	// business failures. Lease/auth/generation/operation conflicts never retry.
	if errors.Is(prepareErr, ErrB1BLeaseLost) || errors.Is(prepareErr, ErrB1BAuthChanged) ||
		errors.Is(prepareErr, ErrB1BStaleGeneration) || errors.Is(prepareErr, ErrB1BProofExpired) ||
		errors.Is(prepareErr, ErrB1BOperationConflict) || errors.Is(prepareErr, ErrB1BReconcileRequired) {
		result.Status = "no_retry"
		result.Err = prepareErr
		return result
	}
	result.RetryOpID, result.RetryStartedAt = d1NewUUID(), time.Now().UTC()
	req := B1BRetryRequest{
		B1BLeaseRequest: B1BLeaseRequest{
			OpID: result.RetryOpID, JobID: claim.JobID, LeaseToken: claim.LeaseToken,
			BucketID: claim.BucketID, BucketEpoch: claim.Epoch, Scope: B1BScope{
				StoreID: claim.StoreID, OwnerID: claim.OwnerID, ParentID: claim.ParentID,
				ChildID: claim.ChildID, ApplicationID: claim.AppID},
			ClaimedGeneration: claim.Generation, ExpectedAuthRevision: claim.AuthRevision,
		},
		Reason: "handler_failed", Delay: 5 * time.Second << min(claim.Attempts-1, 6),
	}
	var deferred *Deferred
	var limited *RateLimited
	switch {
	case errors.As(prepareErr, &deferred):
		req.Reason = deferred.Reason
		req.RefundAttempt = true
		if deferred.Delay > 0 {
			req.Delay = deferred.Delay
		}
	case errors.Is(prepareErr, ErrScopeUnavailable):
		req.Reason = DeferAuthorization
		req.RefundAttempt = true
		req.Delay = time.Minute
	case errors.As(prepareErr, &limited):
		req.Reason = "rate_limited"
		req.RefundAttempt = true
		if !limited.Shared {
			req.Cooldown = max(time.Minute, limited.RetryAfter)
			req.Delay = req.Cooldown
		}
	case errors.Is(prepareErr, ErrPermanentScope):
		req.Reason = "scope_rejected"
		req.Terminal = true
	case errors.Is(prepareErr, ErrScope):
		req.Reason = "scope_rejected"
	case errors.Is(prepareErr, context.DeadlineExceeded):
		req.Reason = "deadline"
	}
	retry := w.inbox.B1BRetry(ctx, req)
	result.Retry = retry
	if retry.State == B1BCommitted {
		result.Status = "retried"
		return result
	}
	result.Status = "retry_unknown"
	result.Err = retry.Err
	return result
}
