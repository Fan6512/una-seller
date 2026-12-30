package meli

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// RunListingWorker runs one bounded worker process with two scope slots.
// Both goroutines share the same request gate and upstream cooldown. The
// full-scan claim excludes overlapping full scans; independent one-item
// backfill work uses the very same two slots and admission cadence.
func (s *Service) RunListingWorker(ctx context.Context, logger *log.Logger) {
	if logger == nil {
		logger = log.Default()
	}
	if ctx.Err() != nil {
		return
	}
	var workers sync.WaitGroup
	if s.cfg.ListingContinuityEnabled {
		workers.Add(1)
		go func() {
			defer workers.Done()
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for ctx.Err() == nil {
				tick, cancel := context.WithTimeout(ctx, 30*time.Second)
				err := s.scheduleListingContinuity(tick)
				cancel()
				if err != nil && ctx.Err() == nil {
					logger.Printf("listing continuity: %s", listingWorkerErrorCode(err))
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}
	for i := 0; i < listingWorkerMaxInFlight; i++ {
		workers.Add(1)
		go func(preferBackfill bool) {
			defer workers.Done()
			for ctx.Err() == nil {
				if err := s.listingWorkerRequests.waitCooldown(ctx); err != nil {
					return
				}
				var worked bool
				var err error
				if preferBackfill {
					worked, err = s.runOrderListingBackfillStep(ctx)
					if !worked && err == nil {
						worked, err = s.runListingTaskStepWithLogger(ctx, logger)
					}
				} else {
					worked, err = s.runListingTaskStepWithLogger(ctx, logger)
					if !worked && err == nil {
						worked, err = s.runOrderListingBackfillStep(ctx)
					}
				}
				preferBackfill = !preferBackfill
				if err != nil && !worked && !errors.Is(err, context.Canceled) {
					logger.Printf("listing sync worker step failed: %s", listingWorkerErrorCode(err))
				}
				if !worked || err != nil {
					timer := time.NewTimer(time.Second)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
				}
			}
		}(i%2 == 0)
	}
	<-ctx.Done()
	workers.Wait()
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
	_, err := s.runListingTaskStepWithLogger(parent, log.Default())
	return err
}

func (s *Service) runListingTaskStepWithLogger(parent context.Context, logger *log.Logger) (worked bool, err error) {
	if logger == nil {
		logger = log.Default()
	}
	started := time.Now()
	phase := "claim"
	result := "checkpoint"
	var claimDuration, authorizeDuration, persistDuration time.Duration
	var timing listingGETTiming
	defer func() {
		if !worked {
			return
		}
		if err != nil {
			result = listingWorkerErrorCode(err)
		}
		logger.Printf("listing sync step result=%s phase=%s claim_ms=%d authorize_ms=%d gate_wait_ms=%d provider_headers_ms=%d provider_body_ms=%d provider_decode_ms=%d provider_status=%d persist_ms=%d total_ms=%d failed_phase=%s",
			result, phase, claimDuration.Milliseconds(), authorizeDuration.Milliseconds(), timing.gateWait.Milliseconds(),
			timing.request.Milliseconds(), timing.body.Milliseconds(), timing.decode.Milliseconds(), timing.httpStatus,
			persistDuration.Milliseconds(), time.Since(started).Milliseconds(), timing.failedPhase)
	}()

	if err := parent.Err(); err != nil {
		return false, err
	}
	claimStarted := time.Now()
	// An already-started claim must be allowed to return its exact lease, even
	// if shutdown races its autocommit. Otherwise a second worker slot can
	// acquire a just-released row but lose the lease token to parent cancellation.
	// This bounded DB-only admission does not extend any provider request.
	claimCtx, stopClaim := context.WithTimeout(context.WithoutCancel(parent), listingWorkerPersistReserve)
	claim, claimErr := s.claimListingTask(claimCtx)
	stopClaim()
	claimDuration = time.Since(claimStarted)
	if errors.Is(claimErr, pgx.ErrNoRows) {
		return false, nil
	}
	if claimErr != nil {
		return false, claimErr
	}
	worked = true
	// A cancelled worker step must not strand its lease until the 60s expiry.
	// The lease token fences this cleanup from a later worker reclaiming the task.
	defer func() {
		if parent.Err() == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(parent), listingWorkerPersistReserve)
		defer cancel()
		if cleanupErr := s.releaseListingTaskLeaseForShutdown(cleanup, claim); cleanupErr != nil {
			logger.Printf("listing sync shutdown lease cleanup failed: %s", listingWorkerErrorCode(cleanupErr))
		}
	}()
	if err := parent.Err(); err != nil {
		return true, err
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	ctx = withStoreOperationScope(withListingWorkerRequestGate(ctx), claim.Owner, claim.Store, false)

	phase = "authorize"
	authorizeStarted := time.Now()
	row, auth, authErr := s.authorizeListingTask(ctx, claim)
	authorizeDuration = time.Since(authorizeStarted)
	if authErr != nil {
		if errors.Is(authErr, ErrStoreOperationsPaused) {
			phase, result = "store_paused", "retry_wait"
			return true, s.releaseListingTaskBeforeSend(ctx, claim, "store_paused")
		}
		if listingBindingUnavailable(authErr) || errors.Is(authErr, ErrReauthorizationRequired) || errors.Is(authErr, ErrRefreshUnknown) {
			phase, result = "authorization_changed", "retry_wait"
			return true, s.releaseListingTaskBeforeSend(ctx, claim, "authorization_changed")
		}
		if permanentListingTaskAuthError(authErr) {
			phase = "authorization_failure"
			result = "failed"
			persistStarted := time.Now()
			err = s.failListingTask(ctx, claim, listingWorkerErrorCode(authErr))
			persistDuration = time.Since(persistStarted)
			return true, err
		}
		phase = "authorization_retry"
		result = "retry_wait"
		persistStarted := time.Now()
		err = s.retryListingTask(ctx, claim, listingRetryDelay(claim.Failures, ""), "listing_authorization_temporary")
		persistDuration = time.Since(persistStarted)
		return true, err
	}

	if !claim.ScanComplete && (claim.Reclaimed || claim.CursorStale) {
		phase = "scan_recovery"
		result = "scan_reset"
		persistStarted := time.Now()
		result, err = s.resetListingTaskScan(ctx, claim, row)
		if result == "queued" {
			result = "scan_reset"
		}
		persistDuration = time.Since(persistStarted)
		if err != nil {
			result = "failed"
			return true, s.failListingTask(ctx, claim, "listing_scan_recovery_failed")
		}
		return true, nil
	}

	if !claim.ScanComplete {
		phase = "scan"
		page, fetchErr := s.fetchListingScanPage(ctx, auth.AccessToken, claim.Seller, claim.ScrollID, &timing)
		persistStarted := time.Now()
		if fetchErr != nil {
			result, err = s.finishListingWorkerRequest(parent, ctx, claim, row, fetchErr, &timing)
		} else {
			result, err = s.stageListingTaskPageResult(ctx, claim, row, page)
		}
		persistDuration = time.Since(persistStarted)
		return true, err
	}

	id := claim.NextItem
	if id == "" {
		phase = "complete"
		result = "completed"
		persistStarted := time.Now()
		err = s.completeListingTask(ctx, claim, row)
		persistDuration = time.Since(persistStarted)
		return true, err
	}

	phase = "detail"
	item, reason, fetchErr := s.fetchListingDetail(ctx, auth.AccessToken, claim.Seller, claim.Scope, id, &timing)
	persistStarted := time.Now()
	if fetchErr != nil {
		if fetchErr == ListingPlatformError(http.StatusNotFound) {
			result = "skipped"
			now := time.Now()
			err = s.saveListingTaskItem(ctx, claim, row, id, nil, &now)
		} else if reason != "" {
			result = "needs_review"
			review := &ListingReview{ListingID: id, Reason: reason, Skippable: reason == "detail_field_format"}
			err = s.reviewListingTask(ctx, claim, row, review, reason)
		} else {
			result, err = s.finishListingWorkerRequest(parent, ctx, claim, row, fetchErr, &timing)
		}
	} else {
		result = "saved"
		if item.Partial {
			result = "partial"
		}
		err = s.saveListingTaskItem(ctx, claim, row, id, &item, nil)
	}
	persistDuration = time.Since(persistStarted)
	return true, err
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

func listingBindingUnavailable(err error) bool {
	return errors.Is(err, ErrStoreNotFound) ||
		errors.Is(err, ErrSiteNotAuthorized) || errors.Is(err, ErrListingAuthorizationChanged)
}

func permanentListingTaskAuthError(err error) bool {
	return listingBindingUnavailable(err) ||
		errors.Is(err, ErrReauthorizationRequired) ||
		errors.Is(err, ErrRefreshUnknown) ||
		errors.Is(err, ErrListingTokenExpired)
}

func (s *Service) handleListingTaskFailure(ctx context.Context, c listingTaskClaim, row tokenSnapshot, cause error, timing *listingGETTiming) error {
	_, err := s.handleListingTaskFailureResult(ctx, c, row, cause, timing)
	return err
}

// releaseListingTaskLeaseForShutdown releases only the lease still owned by
// this worker. The token predicate prevents an old executor from touching a
// task that has already been reclaimed by another worker.
func (s *Service) releaseListingTaskLeaseForShutdown(ctx context.Context, c listingTaskClaim) error {
	// A canceled scan request has an ambiguous upstream outcome. Never resume
	// with its old cursor: restart discovery while keeping unique IDs and any
	// already-saved listing details. A completed scan is in the detail phase
	// and must retain its scan result.
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='retry_wait',
		scroll_id=CASE WHEN NOT scan_complete AND scroll_id<>'' THEN '' ELSE scroll_id END,
		scroll_id_updated_at=CASE WHEN NOT scan_complete AND scroll_id<>'' THEN NULL
			WHEN scroll_id='' THEN NULL ELSE scroll_id_updated_at END,
		reported_total=CASE WHEN NOT scan_complete AND scroll_id<>'' THEN NULL ELSE reported_total END,
		scan_restarts=scan_restarts+CASE WHEN NOT scan_complete AND scroll_id<>'' THEN 1 ELSE 0 END,
		next_due_at=clock_timestamp(),error_code='listing_worker_shutdown',
		lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
		WHERE id=$1::uuid AND state='running' AND lease_token=$2::uuid`,
		c.ID, c.LeaseToken)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 1 {
		return errListingTaskLease
	}
	return nil
}

// Admission failures are local, not provider failures. Use a short cleanup
// context from the worker parent so an exhausted step cannot strand its lease.
func (s *Service) finishListingWorkerRequest(parent, ctx context.Context, c listingTaskClaim, row tokenSnapshot, cause error, timing *listingGETTiming) (string, error) {
	if errors.Is(cause, ErrStoreOperationsPaused) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(parent), listingWorkerPersistReserve)
		defer cancel()
		return "retry_wait", s.releaseListingTaskBeforeSend(cleanup, c, "store_paused")
	}
	if listingBindingUnavailable(cause) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(parent), listingWorkerPersistReserve)
		defer cancel()
		return "retry_wait", s.releaseListingTaskBeforeSend(cleanup, c, "authorization_changed")
	}
	if timing != nil && timing.failedPhase == "worker_request_gate" {
		if err := parent.Err(); err != nil {
			return "", err
		}
		delay := time.Second
		var deferred *listingWorkerDeferred
		if errors.As(cause, &deferred) {
			delay = deferred.delay
		}
		cleanup, cancel := context.WithTimeout(parent, listingWorkerPersistReserve)
		defer cancel()
		return "retry_wait", s.deferListingTask(cleanup, c, row, delay)
	}
	return s.handleListingTaskFailureResult(ctx, c, row, cause, timing)
}

func (s *Service) handleListingTaskFailureResult(ctx context.Context, c listingTaskClaim, row tokenSnapshot, cause error, timing *listingGETTiming) (string, error) {
	if errors.Is(cause, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return "", context.Canceled
	}
	var platform ListingPlatformError
	if errors.As(cause, &platform) && (platform == http.StatusBadRequest || platform == http.StatusNotFound || platform == http.StatusGone) && c.ScrollID != "" && !c.ScanComplete {
		// The official contract does not document cursor-expiry status codes.
		// Stop for review instead of guessing that an arbitrary 4xx is expiry.
		return "needs_review", s.reviewListingTask(ctx, c, row, nil, "listing_scan_cursor_rejected")
	}
	interruption := listingInterruption(cause)
	if interruption.Retryable {
		retryAfter := ""
		if timing != nil {
			retryAfter = timing.retryAfter
		}
		delay := listingRetryDelay(c.Failures, retryAfter)
		// Use the same three-minute safety window as claimListingTask. The
		// platform cursor expires after five minutes, so restart before a long
		// Retry-After can wake with a cursor the worker already considers stale.
		cursorMayExpire := !c.ScanComplete && c.ScrollID != "" && delay >= 3*time.Minute
		ambiguousScan := cursorMayExpire || (!c.ScanComplete && timing != nil &&
			(timing.failedPhase == "response_headers" || timing.failedPhase == "response_body" ||
				(timing.httpStatus >= 500 && timing.httpStatus < 600)))
		if ambiguousScan {
			return s.retryListingTaskScan(ctx, c, row, delay, interruption.Code, cursorMayExpire)
		}
		return "retry_wait", s.retryListingTask(ctx, c, delay, interruption.Code)
	}
	return "failed", s.failListingTask(ctx, c, interruption.Code)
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

// Before-send suspension releases only the existing lease and leaves scan
// cursor, completed items and failure budget intact. A stale cursor will be
// handled by the normal restart guard when the store is resumed.
func (s *Service) releaseListingTaskBeforeSend(ctx context.Context, c listingTaskClaim, code string) error {
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='retry_wait',
 next_due_at=clock_timestamp()+CASE WHEN $3='authorization_changed' THEN interval '30 seconds' ELSE interval '0' END,
 error_code=$3,lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
 WHERE id=$1::uuid AND state='running' AND lease_token=$2::uuid`, c.ID, c.LeaseToken, code)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	return nil
}

// Schedule local work only. All provider traffic stays on the two paced slots.
func (s *Service) scheduleListingContinuity(ctx context.Context) error {
	rows, err := s.db.Query(ctx, `SELECT c.owner_user_id::text,c.id::text FROM app.meli_store_connections c
 LEFT JOIN LATERAL (
   SELECT id,total_scopes FROM app.meli_listing_sync_runs
   WHERE store_id=c.id AND owner_user_id=c.owner_user_id AND parent_seller_id=c.seller_id
   ORDER BY created_at DESC,id DESC LIMIT 1
 ) r ON true
 WHERE c.status='connected' AND c.operations_enabled AND c.unbound_at IS NULL AND c.marketplaces_status='verified'
 AND CASE WHEN jsonb_typeof(c.marketplaces)='array' THEN jsonb_array_length(c.marketplaces)>0 ELSE false END
 AND (r.total_scopes IS DISTINCT FROM CASE WHEN jsonb_typeof(c.marketplaces)='array' THEN jsonb_array_length(c.marketplaces) END
      OR (SELECT count(*) FROM app.meli_listing_sync_run_tasks rt JOIN app.meli_listing_tasks t ON rt.task_id=t.id
          WHERE rt.run_id=r.id AND t.store_id=c.id AND t.owner_user_id=c.owner_user_id AND `+listingTaskCurrentBinding+`) <> r.total_scopes)
 ORDER BY c.id`)
	if err != nil {
		return err
	}
	type target struct{ owner, store string }
	stores, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (target, error) { var v target; e := r.Scan(&v.owner, &v.store); return v, e })
	if err != nil {
		return err
	}
	var first error
	for _, v := range stores {
		if _, err = s.startListingInitialization(ctx, v.owner, v.store, true); err != nil && first == nil {
			first = err
		}
	}
	// Reuse a completed scope only. Recycle its temporary discovery set in
	// the same statement; neither listing data nor interrupted work is cleared.
	_, err = s.db.Exec(ctx, `WITH due AS (
 SELECT t.id FROM app.meli_listing_tasks t JOIN app.meli_store_connections c
 ON c.id=t.store_id AND c.owner_user_id=t.owner_user_id AND c.seller_id=t.parent_seller_id
 WHERE t.state='completed' AND t.finished_at<now()-interval '24 hours'
 AND t.site_id<>'CBT' AND c.operations_enabled AND `+listingTaskCurrentBinding+`
 ORDER BY t.finished_at LIMIT 1 FOR UPDATE OF t SKIP LOCKED
 ), scheduled AS (
 UPDATE app.meli_listing_tasks t SET incremental=true,state='queued',scan_complete=false,finished_at=NULL,
 reported_total=NULL,scroll_id='',scroll_id_updated_at=NULL,next_due_at=now(),updated_at=now(),
 consecutive_failures=0,scan_restarts=0,incomplete_scan_retries=0,cursor_expiry_restarts=0,error_code='',review=NULL
 FROM due WHERE t.id=due.id RETURNING t.id)
 DELETE FROM app.meli_listing_task_items i USING scheduled WHERE i.task_id=scheduled.id`)
	return errors.Join(first, err)
}
