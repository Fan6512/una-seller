package meli

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collectors/billing"
	"github.com/jackc/pgx/v5"
)

const billingCollectorLock int64 = 2026112702
const billingEstimateAlgorithmVersion = 3

type billingCollectionTarget struct {
	owner, store, order, pack, shipment string
	scope                               OrderScope
	evidence, revision                  string
	lastUpdated                         time.Time
	snapshot, attempt                   []byte
}

type billingCollectionAttempt struct {
	Evidence         string               `json:"evidence"`
	Algorithm        int                  `json:"algorithm"`
	State            string               `json:"state"`
	BillingAttempts  int                  `json:"billing_attempts"`
	RelationAttempts int                  `json:"relation_attempts"`
	RetryUnix        int64                `json:"retry_unix"`
	Preview          *BillingOrderPreview `json:"preview,omitempty"`
	Reason           string               `json:"reason,omitempty"`
}

type billingCollectionWork struct {
	target  billingCollectionTarget
	attempt billingCollectionAttempt
	stats   *billingPassStats
}

type billingPassStats struct {
	targets, done, review, retries int
	lockBusy                       bool
}

// Select one bounded global batch fairly across every eligible scope. Each
// scope is ranked independently and least-recently scheduled scopes go first, so one busy scope cannot consume all ten
// slots before other connected sites/stores are serviced. Provider calls are
// still grouped by scope below; no full-account export or per-order polling.
func (s *Service) billingCollectionTargets(ctx context.Context, now time.Time) ([]billingCollectionTarget, error) {
	rows, err := s.db.Query(ctx, `WITH candidates AS (
	SELECT c.owner_user_id::text AS owner_id,o.store_id::text AS store_id,o.site_id,o.logistic_type,
		o.order_id,o.pack_id,o.shipment_id,o.date_created,o.last_updated,
		`+expectedProfitEvidence+` AS evidence,`+expectedProfitRevision+` AS revision,
		o.billing_snapshot,o.expected_profit_billing_attempt AS attempt
	FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
	WHERE c.status='connected' AND c.marketplaces_status='verified'
	  AND o.expected_profit_confirmation IS NULL AND `+expectedProfitEstimateEligible+`
	  AND o.date_created BETWEEN $1::timestamptz-interval '60 days' AND $1::timestamptz-interval '1 hour'
	  AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m(value)
	    WHERE m.value->>'site_id'=o.site_id AND m.value->>'logistic_type'=o.logistic_type
	      AND m.value->>'user_id'=o.seller_id)
	), scope_fairness AS (
	SELECT owner_id,store_id,site_id,logistic_type,
		COALESCE(MAX(CASE WHEN attempt->>'evidence'=evidence AND attempt->>'retry_unix' ~ '^[0-9]{1,12}
	SELECT owner_id,store_id,site_id,logistic_type,order_id,pack_id,shipment_id,
		last_updated,evidence,revision,billing_snapshot,attempt
	FROM ranked
	ORDER BY scope_retry_rank,scope_rank,scope_first_due,store_id,site_id,logistic_type,date_created,order_id
	LIMIT $3`, now, now.Unix(), billing.MaxBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []billingCollectionTarget
	for rows.Next() {
		var t billingCollectionTarget
		if err := rows.Scan(&t.owner, &t.store, &t.scope.Site, &t.scope.Logistic, &t.order, &t.pack, &t.shipment,
			&t.lastUpdated, &t.evidence, &t.revision, &t.snapshot, &t.attempt); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

type billingCollectionScopeKey struct {
	owner, store, site, logistic string
}

// Keep the global ten-order budget, but preserve one official Billing batch
// per authorized store/site/logistics scope and retain first-seen fairness.
func groupBillingCollectionWorks(works []billingCollectionWork) [][]billingCollectionWork {
	indexes := make(map[billingCollectionScopeKey]int)
	groups := make([][]billingCollectionWork, 0)
	for _, work := range works {
		t := work.target
		key := billingCollectionScopeKey{owner: t.owner, store: t.store, site: t.scope.Site, logistic: t.scope.Logistic}
		index, ok := indexes[key]
		if !ok {
			index = len(groups)
			indexes[key] = index
			groups = append(groups, nil)
		}
		groups[index] = append(groups[index], work)
	}
	return groups
}

// CAS binds the captured full order and authorization to the durable attempt.
// A new cost or manual confirmation may win the race; we never overwrite it.
func (s *Service) saveBillingCollectionState(ctx context.Context, w billingCollectionWork, finish bool, net *BillingEstimatedUSDNet) error {
	t := w.target
	raw, err := json.Marshal(w.attempt)
	if err != nil {
		return err
	}
	var estimate any
	if net != nil {
		stored, err := newStoredBillingEstimate(*net, t.evidence)
		if err != nil {
			return err
		}
		b, err := json.Marshal(stored)
		if err != nil {
			return err
		}
		estimate = string(b)
	}
	var id string
	err = s.db.QueryRow(ctx, `WITH authorized AS (
		SELECT c.* FROM app.meli_store_connections c
		WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid FOR SHARE
	)
	UPDATE app.meli_orders o SET expected_profit_billing_attempt=$7::jsonb,
		expected_profit_billing_estimate=CASE WHEN $8::boolean THEN $9::jsonb ELSE o.expected_profit_billing_estimate END
	FROM authorized c WHERE o.store_id=c.id AND `+expectedProfitScope+`
	AND o.expected_profit_confirmation IS NULL AND `+expectedProfitEstimateEligible+`
	AND `+expectedProfitRevision+`=$6 RETURNING o.order_id`,
		t.store, t.owner, t.scope.Site, t.scope.Logistic, t.order, t.revision, string(raw), finish, estimate).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOrderAuthorizationChanged
	}
	if err == nil && finish && w.stats != nil {
		switch w.attempt.State {
		case "done":
			w.stats.done++
		case "review":
			w.stats.review++
		}
	}
	return err
}

func reusableBillingPreview(t billingCollectionTarget) *BillingOrderPreview {
	var snap storedOrderBilling
	if json.Unmarshal(t.snapshot, &snap) != nil || snap.ShipmentID != t.shipment ||
		snap.Preview.OrderID != t.order || !snap.Preview.Available || !snap.Preview.TaxDetailsArrayPresent ||
		(t.scope.Site == "MLB" && snap.Preview.SaleFeeStatus == "missing") || snap.Preview.CheckedAt == nil ||
		snap.Preview.CheckedAt.Before(t.lastUpdated) {
		return nil
	}
	return &snap.Preview
}

func (s *Service) refreshBillingEstimates(ctx context.Context, now time.Time) error {
	return s.refreshBillingEstimatesPass(ctx, now, &billingPassStats{})
}

func (s *Service) refreshBillingEstimatesPass(ctx context.Context, now time.Time, stats *billingPassStats) error {
	ctx = backgroundOrderRead(ctx)
	// One active pass even when two API processes overlap. The dedicated
	// session holds only an advisory lock, not a database transaction.
	conn, err := s.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", billingCollectorLock).Scan(&locked); err != nil {
		// The server may have acquired the session lock before Scan failed.
		// Remove the physical connection from the pool, even on cancellation.
		uncertain := conn.Hijack()
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = uncertain.Close(cleanup)
		return err
	}
	if !locked {
		stats.lockBusy = true
		return nil
	}
	defer func() {
		unlock, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var released bool
		if err := conn.QueryRow(unlock, "SELECT pg_advisory_unlock($1)", billingCollectorLock).Scan(&released); err != nil || !released {
			uncertain := conn.Hijack()
			cleanup, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			_ = uncertain.Close(cleanup)
		}
	}()
	targets, err := s.billingCollectionTargets(ctx, now)
	stats.targets = len(targets)
	if err != nil || len(targets) == 0 {
		return err
	}
	var ready, fresh []billingCollectionWork
	retry := now.Add(billing.Interval).Unix()
	for _, t := range targets {
		a := billingCollectionAttempt{}
		if json.Unmarshal(t.attempt, &a) != nil || a.Evidence != t.evidence {
			a = billingCollectionAttempt{Evidence: t.evidence, Algorithm: billingEstimateAlgorithmVersion}
		}
		w := billingCollectionWork{target: t, attempt: a, stats: stats}
		// Also repairs an exhausted attempt left by a crash before finalization.
		if (a.State == "pending" && a.BillingAttempts >= billing.MaxAttempts) ||
			(a.State == "billing_read" && a.RelationAttempts >= billing.MaxAttempts) {
			w.attempt.State, w.attempt.Preview, w.attempt.Reason = "review", nil, "attempts_exhausted"
			if err := s.saveBillingCollectionState(ctx, w, true, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
				return err
			}
			continue
		}
		switch {
		case a.State == "billing_read":
			if a.Preview == nil || a.Preview.OrderID != t.order || !a.Preview.Available || a.Preview.CheckedAt == nil {
				w.attempt.State, w.attempt.Preview, w.attempt.Reason = "review", nil, "invalid_saved_preview"
				if err := s.saveBillingCollectionState(ctx, w, true, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
					return err
				}
				continue
			}
			ready = append(ready, w)
		default:
			if cached := reusableBillingPreview(t); cached != nil {
				w.attempt.State, w.attempt.Preview = "billing_read", cached
				w.attempt.RetryUnix = now.Unix()
				if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
					continue
				} else if err != nil {
					return err
				}
				ready = append(ready, w)
				continue
			}
			w.attempt.State, w.attempt.Preview = "pending", nil
			w.attempt.BillingAttempts++
			w.attempt.RetryUnix = retry
			if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
				continue
			} else if err != nil {
				return err
			}
			fresh = append(fresh, w)
		}
	}
	var passErr error
	for _, batch := range groupBillingCollectionWorks(fresh) {
		if ctx.Err() != nil {
			return errors.Join(passErr, ctx.Err())
		}
		first := batch[0].target
		ids := make([]string, len(batch))
		for i, w := range batch {
			ids[i] = w.target.order
		}
		page, sent, readErr := retryBillingBusy(ctx, stats, func(read context.Context) (BillingPreviewPage, error) {
			return s.readOrderBillingMode(read, first.owner, first.store, first.scope, ids, false, false)
		})
		if readErr == nil && len(page.Items) != len(batch) {
			readErr = ErrOrderInvalidResponse
		}
		if readErr == nil {
			for i, w := range batch {
				if page.Items[i].OrderID != w.target.order {
					readErr = ErrOrderInvalidResponse
					break
				}
			}
		}
		if readErr != nil {
			cleanupErr := s.finishBillingCollectionFailure(ctx, batch, false, sent, readErr)
			passErr = errors.Join(passErr, cleanupErr)
			if ctx.Err() != nil {
				return passErr
			}
			continue
		}
		observed := time.Now().UTC()
		for i, w := range batch {
			item := page.Items[i]
			if !item.Available {
				w.attempt.Reason = "billing_unavailable"
				if w.attempt.BillingAttempts >= billing.MaxAttempts {
					w.attempt.State = "review"
				}
				if err := s.saveBillingCollectionState(ctx, w, true, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
					return errors.Join(passErr, err)
				}
				continue
			}
			item.CheckedAt = &observed
			w.attempt.State, w.attempt.Preview, w.attempt.Reason = "billing_read", &item, ""
			w.attempt.RetryUnix = now.Unix()
			if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
				continue
			} else if err != nil {
				return errors.Join(passErr, err)
			}
			ready = append(ready, w)
		}
	}
	// A successful Billing response is persisted before any relationship reads.
	// If these fail, the next pass resumes the saved preview, not Billing.
	for _, w := range ready {
		if ctx.Err() != nil {
			return errors.Join(passErr, ctx.Err())
		}
		t := w.target
		w.attempt.RelationAttempts++
		w.attempt.RetryUnix = retry
		if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
			continue
		} else if err != nil {
			return err
		}
		report, sent, err := retryBillingBusy(ctx, stats, func(read context.Context) (BillingProbeReport, error) {
			return s.probeBillingByPack(read, t.owner, t.store, t.scope, t.pack, w.attempt.Preview)
		})
		if err != nil {
			cleanupErr := s.finishBillingCollectionFailure(ctx, []billingCollectionWork{w}, true, sent, err)
			passErr = errors.Join(passErr, cleanupErr)
			if ctx.Err() != nil {
				return passErr
			}
			continue
		}
		w.attempt.Preview = nil
		w.attempt.State, w.attempt.Reason = "review", "estimate_gate_rejected"
		if report.BillingEstimate != nil {
			w.attempt.State, w.attempt.Reason = "done", ""
		}
		if err := s.saveBillingCollectionState(ctx, w, true, report.BillingEstimate); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
			return err
		}
	}
	return passErr
}

// The marker is set at the existing GET transport boundary. Local contention
// or cooldown before any provider read does not spend the attempt budget.
type billingRequestMarkerKey struct{}

func withBillingRequestMarker(ctx context.Context, sent *bool) context.Context {
	return context.WithValue(ctx, billingRequestMarkerKey{}, sent)
}

func markBillingRequest(ctx context.Context) {
	if sent, ok := ctx.Value(billingRequestMarkerKey{}).(*bool); ok {
		*sent = true
	}
}

// Retry only a busy stage that has not reached the provider transport boundary.
// Keep the original pass context, authorization checks, foreground priority,
// pacing and shared locks. No extra durable attempt is reserved for these
// admission retries, and a partially completed relation stage is never replayed.
func retryBillingBusy[T any](ctx context.Context, stats *billingPassStats, read func(context.Context) (T, error)) (T, bool, error) {
	var sent bool
	readCtx := withBillingRequestMarker(ctx, &sent)
	result, err := read(readCtx)
	for _, delay := range []time.Duration{time.Second, 3 * time.Second, 7 * time.Second} {
		if sent || !errors.Is(err, ErrOrderBusy) {
			break
		}
		if ctx.Err() != nil {
			return result, sent, errors.Join(err, ctx.Err())
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			// Preserve the unsent busy reason so cleanup refunds the reserved attempt.
			return result, sent, errors.Join(err, ctx.Err())
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return result, sent, errors.Join(err, ctx.Err())
		}
		stats.retries++
		next, nextErr := read(readCtx)
		if !sent && ctx.Err() != nil &&
			(errors.Is(nextErr, context.Canceled) || errors.Is(nextErr, context.DeadlineExceeded)) {
			return next, sent, errors.Join(err, nextErr)
		}
		result, err = next, nextErr
	}
	return result, sent, err
}

// A cancelled busy retry keeps its refund eligibility but reports interruption
// rather than attributing a shutdown to continued lock contention.
func billingCollectionFailureReason(cause error) (reason string, refundable bool) {
	var rateLimit *OrderRateLimitError
	busy := errors.Is(cause, ErrOrderBusy)
	limited := errors.As(cause, &rateLimit)
	switch {
	case errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, context.Canceled):
		return "request_interrupted", busy || limited
	case busy:
		return "request_busy", true
	case limited:
		return "rate_limited", true
	default:
		return "provider_read_failed", false
	}
}

func (s *Service) finishBillingCollectionFailure(ctx context.Context, works []billingCollectionWork, relation, sent bool, cause error) error {
	reason, refundable := billingCollectionFailureReason(cause)
	// A separate bounded cleanup context also records timeouts/cancellation.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for _, w := range works {
		count := &w.attempt.BillingAttempts
		if relation {
			count = &w.attempt.RelationAttempts
		}
		if !sent && refundable && *count > 0 {
			*count--
		}
		w.attempt.Reason = reason
		finish := *count >= billing.MaxAttempts
		if finish {
			w.attempt.State, w.attempt.Preview = "review", nil
		}
		if err := s.saveBillingCollectionState(cleanup, w, finish, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
			return errors.Join(cause, err)
		}
	}
	return cause
}

func (s *Service) RunBillingCollector(ctx context.Context, logger *log.Logger) {
	billing.Run(ctx, logger, func(pass context.Context, now time.Time) error {
		stats := billingPassStats{}
		err := s.refreshBillingEstimatesPass(pass, now, &stats)
		result := "ok"
		if err != nil {
			result = "unavailable"
		} else if stats.lockBusy {
			result = "lock_busy"
		}
		// Only aggregate counts and a fixed status; no identifiers or raw errors.
		logger.Printf("%s pass result=%s targets=%d done=%d review=%d deferred=%d retries=%d",
			billing.ID, result, stats.targets, stats.done, stats.review, stats.targets-stats.done-stats.review, stats.retries)
		return err
	})
}

			THEN (attempt->>'retry_unix')::bigint ELSE 0 END),0) AS scope_retry_rank
	FROM candidates GROUP BY owner_id,store_id,site_id,logistic_type
	), due AS (
	SELECT * FROM candidates WHERE attempt->>'evidence' IS DISTINCT FROM evidence
	OR (attempt->>'state' IN ('pending','billing_read')
	  AND CASE WHEN attempt->>'retry_unix' ~ '^[0-9]{1,12}
	SELECT owner_id,store_id,site_id,logistic_type,order_id,pack_id,shipment_id,
		last_updated,evidence,revision,billing_snapshot,attempt
	FROM ranked
	ORDER BY scope_rank,scope_first_due,store_id,site_id,logistic_type,date_created,order_id
	LIMIT $3`, now, now.Unix(), billing.MaxBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []billingCollectionTarget
	for rows.Next() {
		var t billingCollectionTarget
		if err := rows.Scan(&t.owner, &t.store, &t.scope.Site, &t.scope.Logistic, &t.order, &t.pack, &t.shipment,
			&t.lastUpdated, &t.evidence, &t.revision, &t.snapshot, &t.attempt); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

type billingCollectionScopeKey struct {
	owner, store, site, logistic string
}

// Keep the global ten-order budget, but preserve one official Billing batch
// per authorized store/site/logistics scope and retain first-seen fairness.
func groupBillingCollectionWorks(works []billingCollectionWork) [][]billingCollectionWork {
	indexes := make(map[billingCollectionScopeKey]int)
	groups := make([][]billingCollectionWork, 0)
	for _, work := range works {
		t := work.target
		key := billingCollectionScopeKey{owner: t.owner, store: t.store, site: t.scope.Site, logistic: t.scope.Logistic}
		index, ok := indexes[key]
		if !ok {
			index = len(groups)
			indexes[key] = index
			groups = append(groups, nil)
		}
		groups[index] = append(groups[index], work)
	}
	return groups
}

// CAS binds the captured full order and authorization to the durable attempt.
// A new cost or manual confirmation may win the race; we never overwrite it.
func (s *Service) saveBillingCollectionState(ctx context.Context, w billingCollectionWork, finish bool, net *BillingEstimatedUSDNet) error {
	t := w.target
	raw, err := json.Marshal(w.attempt)
	if err != nil {
		return err
	}
	var estimate any
	if net != nil {
		stored, err := newStoredBillingEstimate(*net, t.evidence)
		if err != nil {
			return err
		}
		b, err := json.Marshal(stored)
		if err != nil {
			return err
		}
		estimate = string(b)
	}
	var id string
	err = s.db.QueryRow(ctx, `WITH authorized AS (
		SELECT c.* FROM app.meli_store_connections c
		WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid FOR SHARE
	)
	UPDATE app.meli_orders o SET expected_profit_billing_attempt=$7::jsonb,
		expected_profit_billing_estimate=CASE WHEN $8::boolean THEN $9::jsonb ELSE o.expected_profit_billing_estimate END
	FROM authorized c WHERE o.store_id=c.id AND `+expectedProfitScope+`
	AND o.expected_profit_confirmation IS NULL AND `+expectedProfitEstimateEligible+`
	AND `+expectedProfitRevision+`=$6 RETURNING o.order_id`,
		t.store, t.owner, t.scope.Site, t.scope.Logistic, t.order, t.revision, string(raw), finish, estimate).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOrderAuthorizationChanged
	}
	if err == nil && finish && w.stats != nil {
		switch w.attempt.State {
		case "done":
			w.stats.done++
		case "review":
			w.stats.review++
		}
	}
	return err
}

func reusableBillingPreview(t billingCollectionTarget) *BillingOrderPreview {
	var snap storedOrderBilling
	if json.Unmarshal(t.snapshot, &snap) != nil || snap.ShipmentID != t.shipment ||
		snap.Preview.OrderID != t.order || !snap.Preview.Available || !snap.Preview.TaxDetailsArrayPresent ||
		(t.scope.Site == "MLB" && snap.Preview.SaleFeeStatus == "missing") || snap.Preview.CheckedAt == nil ||
		snap.Preview.CheckedAt.Before(t.lastUpdated) {
		return nil
	}
	return &snap.Preview
}

func (s *Service) refreshBillingEstimates(ctx context.Context, now time.Time) error {
	return s.refreshBillingEstimatesPass(ctx, now, &billingPassStats{})
}

func (s *Service) refreshBillingEstimatesPass(ctx context.Context, now time.Time, stats *billingPassStats) error {
	ctx = backgroundOrderRead(ctx)
	// One active pass even when two API processes overlap. The dedicated
	// session holds only an advisory lock, not a database transaction.
	conn, err := s.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", billingCollectorLock).Scan(&locked); err != nil {
		// The server may have acquired the session lock before Scan failed.
		// Remove the physical connection from the pool, even on cancellation.
		uncertain := conn.Hijack()
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = uncertain.Close(cleanup)
		return err
	}
	if !locked {
		stats.lockBusy = true
		return nil
	}
	defer func() {
		unlock, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var released bool
		if err := conn.QueryRow(unlock, "SELECT pg_advisory_unlock($1)", billingCollectorLock).Scan(&released); err != nil || !released {
			uncertain := conn.Hijack()
			cleanup, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			_ = uncertain.Close(cleanup)
		}
	}()
	targets, err := s.billingCollectionTargets(ctx, now)
	stats.targets = len(targets)
	if err != nil || len(targets) == 0 {
		return err
	}
	var ready, fresh []billingCollectionWork
	retry := now.Add(billing.Interval).Unix()
	for _, t := range targets {
		a := billingCollectionAttempt{}
		if json.Unmarshal(t.attempt, &a) != nil || a.Evidence != t.evidence {
			a = billingCollectionAttempt{Evidence: t.evidence, Algorithm: billingEstimateAlgorithmVersion}
		}
		w := billingCollectionWork{target: t, attempt: a, stats: stats}
		// Also repairs an exhausted attempt left by a crash before finalization.
		if (a.State == "pending" && a.BillingAttempts >= billing.MaxAttempts) ||
			(a.State == "billing_read" && a.RelationAttempts >= billing.MaxAttempts) {
			w.attempt.State, w.attempt.Preview, w.attempt.Reason = "review", nil, "attempts_exhausted"
			if err := s.saveBillingCollectionState(ctx, w, true, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
				return err
			}
			continue
		}
		switch {
		case a.State == "billing_read":
			if a.Preview == nil || a.Preview.OrderID != t.order || !a.Preview.Available || a.Preview.CheckedAt == nil {
				w.attempt.State, w.attempt.Preview, w.attempt.Reason = "review", nil, "invalid_saved_preview"
				if err := s.saveBillingCollectionState(ctx, w, true, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
					return err
				}
				continue
			}
			ready = append(ready, w)
		default:
			if cached := reusableBillingPreview(t); cached != nil {
				w.attempt.State, w.attempt.Preview = "billing_read", cached
				w.attempt.RetryUnix = now.Unix()
				if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
					continue
				} else if err != nil {
					return err
				}
				ready = append(ready, w)
				continue
			}
			w.attempt.State, w.attempt.Preview = "pending", nil
			w.attempt.BillingAttempts++
			w.attempt.RetryUnix = retry
			if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
				continue
			} else if err != nil {
				return err
			}
			fresh = append(fresh, w)
		}
	}
	var passErr error
	for _, batch := range groupBillingCollectionWorks(fresh) {
		if ctx.Err() != nil {
			return errors.Join(passErr, ctx.Err())
		}
		first := batch[0].target
		ids := make([]string, len(batch))
		for i, w := range batch {
			ids[i] = w.target.order
		}
		page, sent, readErr := retryBillingBusy(ctx, stats, func(read context.Context) (BillingPreviewPage, error) {
			return s.readOrderBillingMode(read, first.owner, first.store, first.scope, ids, false, false)
		})
		if readErr == nil && len(page.Items) != len(batch) {
			readErr = ErrOrderInvalidResponse
		}
		if readErr == nil {
			for i, w := range batch {
				if page.Items[i].OrderID != w.target.order {
					readErr = ErrOrderInvalidResponse
					break
				}
			}
		}
		if readErr != nil {
			cleanupErr := s.finishBillingCollectionFailure(ctx, batch, false, sent, readErr)
			passErr = errors.Join(passErr, cleanupErr)
			if ctx.Err() != nil {
				return passErr
			}
			continue
		}
		observed := time.Now().UTC()
		for i, w := range batch {
			item := page.Items[i]
			if !item.Available {
				w.attempt.Reason = "billing_unavailable"
				if w.attempt.BillingAttempts >= billing.MaxAttempts {
					w.attempt.State = "review"
				}
				if err := s.saveBillingCollectionState(ctx, w, true, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
					return errors.Join(passErr, err)
				}
				continue
			}
			item.CheckedAt = &observed
			w.attempt.State, w.attempt.Preview, w.attempt.Reason = "billing_read", &item, ""
			w.attempt.RetryUnix = now.Unix()
			if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
				continue
			} else if err != nil {
				return errors.Join(passErr, err)
			}
			ready = append(ready, w)
		}
	}
	// A successful Billing response is persisted before any relationship reads.
	// If these fail, the next pass resumes the saved preview, not Billing.
	for _, w := range ready {
		if ctx.Err() != nil {
			return errors.Join(passErr, ctx.Err())
		}
		t := w.target
		w.attempt.RelationAttempts++
		w.attempt.RetryUnix = retry
		if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
			continue
		} else if err != nil {
			return err
		}
		report, sent, err := retryBillingBusy(ctx, stats, func(read context.Context) (BillingProbeReport, error) {
			return s.probeBillingByPack(read, t.owner, t.store, t.scope, t.pack, w.attempt.Preview)
		})
		if err != nil {
			cleanupErr := s.finishBillingCollectionFailure(ctx, []billingCollectionWork{w}, true, sent, err)
			passErr = errors.Join(passErr, cleanupErr)
			if ctx.Err() != nil {
				return passErr
			}
			continue
		}
		w.attempt.Preview = nil
		w.attempt.State, w.attempt.Reason = "review", "estimate_gate_rejected"
		if report.BillingEstimate != nil {
			w.attempt.State, w.attempt.Reason = "done", ""
		}
		if err := s.saveBillingCollectionState(ctx, w, true, report.BillingEstimate); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
			return err
		}
	}
	return passErr
}

// The marker is set at the existing GET transport boundary. Local contention
// or cooldown before any provider read does not spend the attempt budget.
type billingRequestMarkerKey struct{}

func withBillingRequestMarker(ctx context.Context, sent *bool) context.Context {
	return context.WithValue(ctx, billingRequestMarkerKey{}, sent)
}

func markBillingRequest(ctx context.Context) {
	if sent, ok := ctx.Value(billingRequestMarkerKey{}).(*bool); ok {
		*sent = true
	}
}

// Retry only a busy stage that has not reached the provider transport boundary.
// Keep the original pass context, authorization checks, foreground priority,
// pacing and shared locks. No extra durable attempt is reserved for these
// admission retries, and a partially completed relation stage is never replayed.
func retryBillingBusy[T any](ctx context.Context, stats *billingPassStats, read func(context.Context) (T, error)) (T, bool, error) {
	var sent bool
	readCtx := withBillingRequestMarker(ctx, &sent)
	result, err := read(readCtx)
	for _, delay := range []time.Duration{time.Second, 3 * time.Second, 7 * time.Second} {
		if sent || !errors.Is(err, ErrOrderBusy) {
			break
		}
		if ctx.Err() != nil {
			return result, sent, errors.Join(err, ctx.Err())
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			// Preserve the unsent busy reason so cleanup refunds the reserved attempt.
			return result, sent, errors.Join(err, ctx.Err())
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return result, sent, errors.Join(err, ctx.Err())
		}
		stats.retries++
		next, nextErr := read(readCtx)
		if !sent && ctx.Err() != nil &&
			(errors.Is(nextErr, context.Canceled) || errors.Is(nextErr, context.DeadlineExceeded)) {
			return next, sent, errors.Join(err, nextErr)
		}
		result, err = next, nextErr
	}
	return result, sent, err
}

// A cancelled busy retry keeps its refund eligibility but reports interruption
// rather than attributing a shutdown to continued lock contention.
func billingCollectionFailureReason(cause error) (reason string, refundable bool) {
	var rateLimit *OrderRateLimitError
	busy := errors.Is(cause, ErrOrderBusy)
	limited := errors.As(cause, &rateLimit)
	switch {
	case errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, context.Canceled):
		return "request_interrupted", busy || limited
	case busy:
		return "request_busy", true
	case limited:
		return "rate_limited", true
	default:
		return "provider_read_failed", false
	}
}

func (s *Service) finishBillingCollectionFailure(ctx context.Context, works []billingCollectionWork, relation, sent bool, cause error) error {
	reason, refundable := billingCollectionFailureReason(cause)
	// A separate bounded cleanup context also records timeouts/cancellation.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for _, w := range works {
		count := &w.attempt.BillingAttempts
		if relation {
			count = &w.attempt.RelationAttempts
		}
		if !sent && refundable && *count > 0 {
			*count--
		}
		w.attempt.Reason = reason
		finish := *count >= billing.MaxAttempts
		if finish {
			w.attempt.State, w.attempt.Preview = "review", nil
		}
		if err := s.saveBillingCollectionState(cleanup, w, finish, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
			return errors.Join(cause, err)
		}
	}
	return cause
}

func (s *Service) RunBillingCollector(ctx context.Context, logger *log.Logger) {
	billing.Run(ctx, logger, func(pass context.Context, now time.Time) error {
		stats := billingPassStats{}
		err := s.refreshBillingEstimatesPass(pass, now, &stats)
		result := "ok"
		if err != nil {
			result = "unavailable"
		} else if stats.lockBusy {
			result = "lock_busy"
		}
		// Only aggregate counts and a fixed status; no identifiers or raw errors.
		logger.Printf("%s pass result=%s targets=%d done=%d review=%d deferred=%d retries=%d",
			billing.ID, result, stats.targets, stats.done, stats.review, stats.targets-stats.done-stats.review, stats.retries)
		return err
	})
}

	    THEN (attempt->>'retry_unix')::bigint ELSE 0 END <= $2)
	), ranked AS (
	SELECT due.*,sf.scope_retry_rank,
		row_number() OVER (PARTITION BY due.owner_id,due.store_id,due.site_id,due.logistic_type
			ORDER BY due.date_created,due.order_id) AS scope_rank,
		min(due.date_created) OVER (PARTITION BY due.owner_id,due.store_id,due.site_id,due.logistic_type) AS scope_first_due
	FROM due JOIN scope_fairness sf USING (owner_id,store_id,site_id,logistic_type)
	)
	SELECT owner_id,store_id,site_id,logistic_type,order_id,pack_id,shipment_id,
		last_updated,evidence,revision,billing_snapshot,attempt
	FROM ranked
	ORDER BY scope_rank,scope_first_due,store_id,site_id,logistic_type,date_created,order_id
	LIMIT $3`, now, now.Unix(), billing.MaxBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []billingCollectionTarget
	for rows.Next() {
		var t billingCollectionTarget
		if err := rows.Scan(&t.owner, &t.store, &t.scope.Site, &t.scope.Logistic, &t.order, &t.pack, &t.shipment,
			&t.lastUpdated, &t.evidence, &t.revision, &t.snapshot, &t.attempt); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

type billingCollectionScopeKey struct {
	owner, store, site, logistic string
}

// Keep the global ten-order budget, but preserve one official Billing batch
// per authorized store/site/logistics scope and retain first-seen fairness.
func groupBillingCollectionWorks(works []billingCollectionWork) [][]billingCollectionWork {
	indexes := make(map[billingCollectionScopeKey]int)
	groups := make([][]billingCollectionWork, 0)
	for _, work := range works {
		t := work.target
		key := billingCollectionScopeKey{owner: t.owner, store: t.store, site: t.scope.Site, logistic: t.scope.Logistic}
		index, ok := indexes[key]
		if !ok {
			index = len(groups)
			indexes[key] = index
			groups = append(groups, nil)
		}
		groups[index] = append(groups[index], work)
	}
	return groups
}

// CAS binds the captured full order and authorization to the durable attempt.
// A new cost or manual confirmation may win the race; we never overwrite it.
func (s *Service) saveBillingCollectionState(ctx context.Context, w billingCollectionWork, finish bool, net *BillingEstimatedUSDNet) error {
	t := w.target
	raw, err := json.Marshal(w.attempt)
	if err != nil {
		return err
	}
	var estimate any
	if net != nil {
		stored, err := newStoredBillingEstimate(*net, t.evidence)
		if err != nil {
			return err
		}
		b, err := json.Marshal(stored)
		if err != nil {
			return err
		}
		estimate = string(b)
	}
	var id string
	err = s.db.QueryRow(ctx, `WITH authorized AS (
		SELECT c.* FROM app.meli_store_connections c
		WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid FOR SHARE
	)
	UPDATE app.meli_orders o SET expected_profit_billing_attempt=$7::jsonb,
		expected_profit_billing_estimate=CASE WHEN $8::boolean THEN $9::jsonb ELSE o.expected_profit_billing_estimate END
	FROM authorized c WHERE o.store_id=c.id AND `+expectedProfitScope+`
	AND o.expected_profit_confirmation IS NULL AND `+expectedProfitEstimateEligible+`
	AND `+expectedProfitRevision+`=$6 RETURNING o.order_id`,
		t.store, t.owner, t.scope.Site, t.scope.Logistic, t.order, t.revision, string(raw), finish, estimate).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOrderAuthorizationChanged
	}
	if err == nil && finish && w.stats != nil {
		switch w.attempt.State {
		case "done":
			w.stats.done++
		case "review":
			w.stats.review++
		}
	}
	return err
}

func reusableBillingPreview(t billingCollectionTarget) *BillingOrderPreview {
	var snap storedOrderBilling
	if json.Unmarshal(t.snapshot, &snap) != nil || snap.ShipmentID != t.shipment ||
		snap.Preview.OrderID != t.order || !snap.Preview.Available || !snap.Preview.TaxDetailsArrayPresent ||
		(t.scope.Site == "MLB" && snap.Preview.SaleFeeStatus == "missing") || snap.Preview.CheckedAt == nil ||
		snap.Preview.CheckedAt.Before(t.lastUpdated) {
		return nil
	}
	return &snap.Preview
}

func (s *Service) refreshBillingEstimates(ctx context.Context, now time.Time) error {
	return s.refreshBillingEstimatesPass(ctx, now, &billingPassStats{})
}

func (s *Service) refreshBillingEstimatesPass(ctx context.Context, now time.Time, stats *billingPassStats) error {
	ctx = backgroundOrderRead(ctx)
	// One active pass even when two API processes overlap. The dedicated
	// session holds only an advisory lock, not a database transaction.
	conn, err := s.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", billingCollectorLock).Scan(&locked); err != nil {
		// The server may have acquired the session lock before Scan failed.
		// Remove the physical connection from the pool, even on cancellation.
		uncertain := conn.Hijack()
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = uncertain.Close(cleanup)
		return err
	}
	if !locked {
		stats.lockBusy = true
		return nil
	}
	defer func() {
		unlock, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var released bool
		if err := conn.QueryRow(unlock, "SELECT pg_advisory_unlock($1)", billingCollectorLock).Scan(&released); err != nil || !released {
			uncertain := conn.Hijack()
			cleanup, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			_ = uncertain.Close(cleanup)
		}
	}()
	targets, err := s.billingCollectionTargets(ctx, now)
	stats.targets = len(targets)
	if err != nil || len(targets) == 0 {
		return err
	}
	var ready, fresh []billingCollectionWork
	retry := now.Add(billing.Interval).Unix()
	for _, t := range targets {
		a := billingCollectionAttempt{}
		if json.Unmarshal(t.attempt, &a) != nil || a.Evidence != t.evidence {
			a = billingCollectionAttempt{Evidence: t.evidence, Algorithm: billingEstimateAlgorithmVersion}
		}
		w := billingCollectionWork{target: t, attempt: a, stats: stats}
		// Also repairs an exhausted attempt left by a crash before finalization.
		if (a.State == "pending" && a.BillingAttempts >= billing.MaxAttempts) ||
			(a.State == "billing_read" && a.RelationAttempts >= billing.MaxAttempts) {
			w.attempt.State, w.attempt.Preview, w.attempt.Reason = "review", nil, "attempts_exhausted"
			if err := s.saveBillingCollectionState(ctx, w, true, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
				return err
			}
			continue
		}
		switch {
		case a.State == "billing_read":
			if a.Preview == nil || a.Preview.OrderID != t.order || !a.Preview.Available || a.Preview.CheckedAt == nil {
				w.attempt.State, w.attempt.Preview, w.attempt.Reason = "review", nil, "invalid_saved_preview"
				if err := s.saveBillingCollectionState(ctx, w, true, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
					return err
				}
				continue
			}
			ready = append(ready, w)
		default:
			if cached := reusableBillingPreview(t); cached != nil {
				w.attempt.State, w.attempt.Preview = "billing_read", cached
				w.attempt.RetryUnix = now.Unix()
				if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
					continue
				} else if err != nil {
					return err
				}
				ready = append(ready, w)
				continue
			}
			w.attempt.State, w.attempt.Preview = "pending", nil
			w.attempt.BillingAttempts++
			w.attempt.RetryUnix = retry
			if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
				continue
			} else if err != nil {
				return err
			}
			fresh = append(fresh, w)
		}
	}
	var passErr error
	for _, batch := range groupBillingCollectionWorks(fresh) {
		if ctx.Err() != nil {
			return errors.Join(passErr, ctx.Err())
		}
		first := batch[0].target
		ids := make([]string, len(batch))
		for i, w := range batch {
			ids[i] = w.target.order
		}
		page, sent, readErr := retryBillingBusy(ctx, stats, func(read context.Context) (BillingPreviewPage, error) {
			return s.readOrderBillingMode(read, first.owner, first.store, first.scope, ids, false, false)
		})
		if readErr == nil && len(page.Items) != len(batch) {
			readErr = ErrOrderInvalidResponse
		}
		if readErr == nil {
			for i, w := range batch {
				if page.Items[i].OrderID != w.target.order {
					readErr = ErrOrderInvalidResponse
					break
				}
			}
		}
		if readErr != nil {
			cleanupErr := s.finishBillingCollectionFailure(ctx, batch, false, sent, readErr)
			passErr = errors.Join(passErr, cleanupErr)
			if ctx.Err() != nil {
				return passErr
			}
			continue
		}
		observed := time.Now().UTC()
		for i, w := range batch {
			item := page.Items[i]
			if !item.Available {
				w.attempt.Reason = "billing_unavailable"
				if w.attempt.BillingAttempts >= billing.MaxAttempts {
					w.attempt.State = "review"
				}
				if err := s.saveBillingCollectionState(ctx, w, true, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
					return errors.Join(passErr, err)
				}
				continue
			}
			item.CheckedAt = &observed
			w.attempt.State, w.attempt.Preview, w.attempt.Reason = "billing_read", &item, ""
			w.attempt.RetryUnix = now.Unix()
			if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
				continue
			} else if err != nil {
				return errors.Join(passErr, err)
			}
			ready = append(ready, w)
		}
	}
	// A successful Billing response is persisted before any relationship reads.
	// If these fail, the next pass resumes the saved preview, not Billing.
	for _, w := range ready {
		if ctx.Err() != nil {
			return errors.Join(passErr, ctx.Err())
		}
		t := w.target
		w.attempt.RelationAttempts++
		w.attempt.RetryUnix = retry
		if err := s.saveBillingCollectionState(ctx, w, false, nil); errors.Is(err, ErrOrderAuthorizationChanged) {
			continue
		} else if err != nil {
			return err
		}
		report, sent, err := retryBillingBusy(ctx, stats, func(read context.Context) (BillingProbeReport, error) {
			return s.probeBillingByPack(read, t.owner, t.store, t.scope, t.pack, w.attempt.Preview)
		})
		if err != nil {
			cleanupErr := s.finishBillingCollectionFailure(ctx, []billingCollectionWork{w}, true, sent, err)
			passErr = errors.Join(passErr, cleanupErr)
			if ctx.Err() != nil {
				return passErr
			}
			continue
		}
		w.attempt.Preview = nil
		w.attempt.State, w.attempt.Reason = "review", "estimate_gate_rejected"
		if report.BillingEstimate != nil {
			w.attempt.State, w.attempt.Reason = "done", ""
		}
		if err := s.saveBillingCollectionState(ctx, w, true, report.BillingEstimate); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
			return err
		}
	}
	return passErr
}

// The marker is set at the existing GET transport boundary. Local contention
// or cooldown before any provider read does not spend the attempt budget.
type billingRequestMarkerKey struct{}

func withBillingRequestMarker(ctx context.Context, sent *bool) context.Context {
	return context.WithValue(ctx, billingRequestMarkerKey{}, sent)
}

func markBillingRequest(ctx context.Context) {
	if sent, ok := ctx.Value(billingRequestMarkerKey{}).(*bool); ok {
		*sent = true
	}
}

// Retry only a busy stage that has not reached the provider transport boundary.
// Keep the original pass context, authorization checks, foreground priority,
// pacing and shared locks. No extra durable attempt is reserved for these
// admission retries, and a partially completed relation stage is never replayed.
func retryBillingBusy[T any](ctx context.Context, stats *billingPassStats, read func(context.Context) (T, error)) (T, bool, error) {
	var sent bool
	readCtx := withBillingRequestMarker(ctx, &sent)
	result, err := read(readCtx)
	for _, delay := range []time.Duration{time.Second, 3 * time.Second, 7 * time.Second} {
		if sent || !errors.Is(err, ErrOrderBusy) {
			break
		}
		if ctx.Err() != nil {
			return result, sent, errors.Join(err, ctx.Err())
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			// Preserve the unsent busy reason so cleanup refunds the reserved attempt.
			return result, sent, errors.Join(err, ctx.Err())
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return result, sent, errors.Join(err, ctx.Err())
		}
		stats.retries++
		next, nextErr := read(readCtx)
		if !sent && ctx.Err() != nil &&
			(errors.Is(nextErr, context.Canceled) || errors.Is(nextErr, context.DeadlineExceeded)) {
			return next, sent, errors.Join(err, nextErr)
		}
		result, err = next, nextErr
	}
	return result, sent, err
}

// A cancelled busy retry keeps its refund eligibility but reports interruption
// rather than attributing a shutdown to continued lock contention.
func billingCollectionFailureReason(cause error) (reason string, refundable bool) {
	var rateLimit *OrderRateLimitError
	busy := errors.Is(cause, ErrOrderBusy)
	limited := errors.As(cause, &rateLimit)
	switch {
	case errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, context.Canceled):
		return "request_interrupted", busy || limited
	case busy:
		return "request_busy", true
	case limited:
		return "rate_limited", true
	default:
		return "provider_read_failed", false
	}
}

func (s *Service) finishBillingCollectionFailure(ctx context.Context, works []billingCollectionWork, relation, sent bool, cause error) error {
	reason, refundable := billingCollectionFailureReason(cause)
	// A separate bounded cleanup context also records timeouts/cancellation.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for _, w := range works {
		count := &w.attempt.BillingAttempts
		if relation {
			count = &w.attempt.RelationAttempts
		}
		if !sent && refundable && *count > 0 {
			*count--
		}
		w.attempt.Reason = reason
		finish := *count >= billing.MaxAttempts
		if finish {
			w.attempt.State, w.attempt.Preview = "review", nil
		}
		if err := s.saveBillingCollectionState(cleanup, w, finish, nil); err != nil && !errors.Is(err, ErrOrderAuthorizationChanged) {
			return errors.Join(cause, err)
		}
	}
	return cause
}

func (s *Service) RunBillingCollector(ctx context.Context, logger *log.Logger) {
	billing.Run(ctx, logger, func(pass context.Context, now time.Time) error {
		stats := billingPassStats{}
		err := s.refreshBillingEstimatesPass(pass, now, &stats)
		result := "ok"
		if err != nil {
			result = "unavailable"
		} else if stats.lockBusy {
			result = "lock_busy"
		}
		// Only aggregate counts and a fixed status; no identifiers or raw errors.
		logger.Printf("%s pass result=%s targets=%d done=%d review=%d deferred=%d retries=%d",
			billing.ID, result, stats.targets, stats.done, stats.review, stats.targets-stats.done-stats.review, stats.retries)
		return err
	})
}
