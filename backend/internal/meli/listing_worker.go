package meli

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// RunListingWorker is a single bounded loop per API instance. Task leases
// prevent duplicate claims for the same child task, but do not impose a shared
// API rate limit across instances. Keep one worker instance enabled until a
// database-wide limiter is introduced.
func (s *Service) RunListingWorker(ctx context.Context, logger *log.Logger) {
	if logger == nil {
		logger = log.Default()
	}
	for {
		if err := s.runListingTaskStep(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Printf("listing sync worker step failed: %s", listingWorkerErrorCode(err))
		}
		// Delay after each completed step, not on a fixed ticker: if a network
		// request takes longer than one second, the next step must still wait.
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func listingWorkerErrorCode(err error) string {
	switch {
	case errors.Is(err, errListingTaskLease):
		return "lease_changed"
	case errors.Is(err, ErrListingAuthorizationChanged), errors.Is(err, ErrSiteNotAuthorized):
		return "authorization_changed"
	case errors.Is(err, ErrStoreNotFound):
		return "store_missing"
	case errors.Is(err, pgx.ErrNoRows):
		return "no_due_task"
	default:
		return "worker_step_error"
	}
}

func (s *Service) runListingTaskStep(parent context.Context) error {
	claim, err := s.claimListingTask(parent)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()

	row, auth, err := s.authorizeListingTask(ctx, claim)
	if err != nil {
		if permanentListingTaskAuthError(err) {
			return s.failListingTask(ctx, claim, listingWorkerErrorCode(err))
		}
		return s.retryListingTask(ctx, claim, listingRetryDelay(claim.Failures, ""), "listing_authorization_temporary")
	}

	// A worker that lost its lease cannot know whether the previous scan
	// response was committed. Re-start discovery and rely on unique IDs.
	if claim.Reclaimed && !claim.ScanComplete {
		if err := s.resetListingTaskScan(ctx, claim, row); err != nil {
			return s.failListingTask(ctx, claim, "listing_scan_recovery_failed")
		}
		return nil
	}

	if !claim.ScanComplete {
		var timing listingGETTiming
		page, fetchErr := s.fetchListingScanPage(ctx, auth.AccessToken, claim.Seller, claim.ScrollID, &timing)
		if fetchErr != nil {
			return s.handleListingTaskFailure(ctx, claim, row, fetchErr, &timing)
		}
		if err := s.stageListingTaskPage(ctx, claim, row, page); err != nil {
			return err
		}
		return nil
	}

	id, err := s.nextListingTaskItem(ctx, claim)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.completeListingTask(ctx, claim, row)
	}
	if err != nil {
		return s.retryListingTask(ctx, claim, listingRetryDelay(claim.Failures, ""), "listing_queue_read_failed")
	}

	// Keep the existing conservative request pacing. Detail requests are
	// deliberately one-at-a-time and never held inside a database transaction.
	timer := time.NewTimer(250 * time.Millisecond)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
	}
	var timing listingGETTiming
	item, reason, fetchErr := s.fetchListingDetail(ctx, auth.AccessToken, claim.Seller, claim.Scope, id, &timing)
	if fetchErr != nil {
		if fetchErr == ListingPlatformError(http.StatusNotFound) {
			now := time.Now()
			return s.saveListingTaskItem(ctx, claim, row, id, nil, &now)
		}
		if reason != "" {
			review := &ListingReview{ListingID: id, Reason: reason, Skippable: reason == "detail_field_format"}
			return s.reviewListingTask(ctx, claim, row, review, reason)
		}
		return s.handleListingTaskFailure(ctx, claim, row, fetchErr, &timing)
	}
	return s.saveListingTaskItem(ctx, claim, row, id, &item, nil)
}

func (s *Service) authorizeListingTask(ctx context.Context, c listingTaskClaim) (tokenSnapshot, AuthorizedStore, error) {
	var auth AuthorizedStore
	var childSeller string
	var err error
	if c.Scope.Site == "CBT" && c.Scope.Logistic == "" {
		auth, err = s.RequireStoreConnection(ctx, c.Owner, c.Store)
	} else {
		auth, childSeller, err = s.RequireSiteConnection(ctx, c.Owner, c.Store, c.Scope.Site, c.Scope.Logistic)
		if err == nil && childSeller != c.Seller {
			err = ErrListingAuthorizationChanged
		}
	}
	if err != nil {
		return tokenSnapshot{}, AuthorizedStore{}, err
	}
	row, seller, err := s.listingScope(ctx, c.Owner, c.Store, c.Scope)
	if err != nil {
		return tokenSnapshot{}, AuthorizedStore{}, err
	}
	if row.sellerID != c.ParentSeller || seller != c.Seller || auth.SellerID != c.ParentSeller {
		return tokenSnapshot{}, AuthorizedStore{}, ErrListingAuthorizationChanged
	}
	if row.expires == nil || !row.expires.After(time.Now().Add(15*time.Second)) {
		return tokenSnapshot{}, AuthorizedStore{}, ErrListingTokenExpired
	}
	return row, auth, nil
}

func permanentListingTaskAuthError(err error) bool {
	return errors.Is(err, ErrStoreNotFound) ||
		errors.Is(err, ErrReauthorizationRequired) ||
		errors.Is(err, ErrRefreshUnknown) ||
		errors.Is(err, ErrSiteNotAuthorized) ||
		errors.Is(err, ErrListingAuthorizationChanged) ||
		errors.Is(err, ErrListingTokenExpired)
}

func (s *Service) handleListingTaskFailure(ctx context.Context, c listingTaskClaim, row tokenSnapshot, cause error, timing *listingGETTiming) error {
	if errors.Is(cause, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	var platform ListingPlatformError
	if errors.As(cause, &platform) && (platform == http.StatusBadRequest || platform == http.StatusNotFound || platform == http.StatusGone) && c.ScrollID != "" && !c.ScanComplete {
		// The official contract does not document cursor-expiry status codes.
		// Stop for review instead of guessing that an arbitrary 4xx is expiry.
		return s.reviewListingTask(ctx, c, row, nil, "listing_scan_cursor_rejected")
	}
	interruption := listingInterruption(cause)
	if interruption.Retryable {
		retryAfter := ""
		if timing != nil {
			retryAfter = timing.retryAfter
		}
		delay := listingRetryDelay(c.Failures, retryAfter)
		// Scroll IDs expire after five minutes. If a rate-limit cooldown or
		// backoff approaches that TTL, restart discovery after the persisted
		// delay rather than waking with an expired cursor. Staged IDs remain.
		cursorMayExpire := !c.ScanComplete && c.ScrollID != "" && delay >= 4*time.Minute
		ambiguousScan := cursorMayExpire || (!c.ScanComplete && timing != nil &&
			(timing.failedPhase == "response_headers" || timing.failedPhase == "response_body" ||
				(timing.httpStatus >= 500 && timing.httpStatus < 600)))
		if ambiguousScan {
			return s.retryListingTaskScan(ctx, c, row, delay, interruption.Code)
		}
		return s.retryListingTask(ctx, c, delay, interruption.Code)
	}
	return s.failListingTask(ctx, c, interruption.Code)
}

func listingRetryDelay(failures int, retryAfter string) time.Duration {
	if retryAfter != "" {
		if seconds, err := strconv.ParseInt(retryAfter, 10, 64); err == nil && seconds >= 0 {
			if seconds == 0 {
				return time.Second
			}
			maxSeconds := int64((1<<63 - 1) / int64(time.Second))
			if seconds > maxSeconds {
				return time.Duration(1<<63 - 1)
			}
			return time.Duration(seconds) * time.Second
		}
		if at, err := http.ParseTime(retryAfter); err == nil {
			if delay := time.Until(at); delay > 0 {
				return delay
			}
			return time.Second
		}
	}
	if failures < 0 {
		failures = 0
	}
	if failures > 9 {
		failures = 9
	}
	return time.Duration(1<<failures) * time.Second
}
