package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const maxOrderListingBackfillFailures = 6

// Enqueue only verified site IDs from the stored order. No fallback to title,
// variation ID or product ID, and no provider calls in the order transaction.
// The caller holds the verified store mapping lock.
// A terminal credential failure may be reopened only by a genuinely newer
// order (not a replay/update of the old order) and a newer locally usable
// store snapshot. The worker still verifies/decrypts before any request.
func enqueueOrderListingBackfills(ctx context.Context, tx orderWriter, store string, scope OrderScope, child string, record OrderRecord) error {
	if !orderScopeValid(scope) || !orderNumber(child) || child[0] == '0' {
		return nil
	}
	ids := make([]string, 0, len(record.Items))
	for _, item := range record.Items {
		if listingID.MatchString(item.ItemID) && strings.HasPrefix(item.ItemID, scope.Site) {
			ids = append(ids, item.ItemID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	_, err := tx.Exec(ctx, `INSERT INTO app.meli_order_listing_backfills AS existing
 (store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id,listing_id)
 SELECT c.id,c.owner_user_id,c.seller_id,$2,$3,$4,u.listing_id
 FROM app.meli_store_connections c CROSS JOIN unnest($5::text[]) AS u(listing_id)
 WHERE c.id=$1::uuid AND c.status='connected' AND c.marketplaces_status='verified'
 AND c.seller_id ~ '^[1-9][0-9]{0,29}$'
 AND (SELECT count(*) FROM jsonb_array_elements(c.marketplaces) m(value)
 WHERE m.value->>'site_id'=$2 AND m.value->>'logistic_type'=$3)=1
 AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m(value)
 WHERE m.value->>'site_id'=$2 AND m.value->>'logistic_type'=$3 AND m.value->>'user_id'=$4)
 AND NOT EXISTS (SELECT 1 FROM app.meli_published_listings p
 WHERE p.store_id=c.id AND p.site_id=$2 AND p.logistic_type=$3 AND p.listing_id=u.listing_id
 AND p.details->>'seller_id'=$4)
 ON CONFLICT (store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id,listing_id)
 DO UPDATE SET state='queued',failures=0,error_code='',next_due_at=clock_timestamp(),
 finished_at=NULL,updated_at=clock_timestamp()
 WHERE existing.state='failed'
 AND existing.error_code IN ('reauthorization_required','refresh_unknown','listing_token_expired')
 AND $6::timestamptz>existing.finished_at AND $6::timestamptz<=clock_timestamp()
 AND EXISTS (SELECT 1 FROM app.meli_store_connections current_store
 WHERE current_store.id=existing.store_id AND current_store.owner_user_id=existing.owner_user_id
 AND current_store.seller_id=existing.parent_seller_id AND current_store.status='connected'
 AND current_store.marketplaces_status='verified' AND current_store.operations_enabled
 AND octet_length(current_store.access_token_ciphertext)>0 AND current_store.refresh_lock IS NULL
 AND current_store.updated_at>existing.finished_at
 AND current_store.access_token_expires_at>clock_timestamp()+interval '60 seconds')`, store, scope.Site, scope.Logistic, child, ids, record.DateCreated)
	return err
}

type orderListingBackfillClaim struct {
	listingTaskClaim
	ItemID       string
	RefreshAfter *time.Time
}

func (s *Service) claimOrderListingBackfill(ctx context.Context) (orderListingBackfillClaim, error) {
	var c orderListingBackfillClaim
	err := s.db.QueryRow(ctx, `WITH candidate AS (
 SELECT t.id FROM app.meli_order_listing_backfills t
 JOIN app.meli_store_connections c ON c.id=t.store_id AND c.owner_user_id=t.owner_user_id
 WHERE c.operations_enabled AND c.status IN ('connected','reauth_required') AND `+listingTaskCurrentMapping+` AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp())
 OR (t.state='running' AND t.lease_until<=clock_timestamp()))
 ORDER BY t.next_due_at,t.id LIMIT 1 FOR UPDATE OF t SKIP LOCKED)
 UPDATE app.meli_order_listing_backfills t SET state='running',
 lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds',updated_at=clock_timestamp()
 FROM candidate c WHERE t.id=c.id
 RETURNING t.id::text,t.owner_user_id::text,t.store_id::text,t.parent_seller_id,t.seller_id,
 t.site_id,t.logistic_type,t.listing_id,t.lease_token::text,t.failures,t.refresh_after`).
		Scan(&c.ID, &c.Owner, &c.Store, &c.ParentSeller, &c.Seller, &c.Scope.Site, &c.Scope.Logistic, &c.ItemID, &c.LeaseToken, &c.Failures, &c.RefreshAfter)
	return c, err
}

// At provider admission, after the existing request gate, recheck the exact
// mapping and token used to prepare this request. Never hold SQL locks over GET.
func (s *Service) checkOrderListingReadPermit(ctx context.Context, c orderListingBackfillClaim, original tokenSnapshot, auth AuthorizedStore) error {
	row, child, err := s.listingScope(ctx, c.Owner, c.Store, c.Scope)
	if err != nil {
		return err
	}
	if row.operationsPaused {
		return ErrStoreOperationsPaused
	}
	if !auth.Verified || auth.SellerID != c.ParentSeller || !bytes.Equal(auth.accessCipher, original.accessCipher) ||
		!bytes.Equal(auth.marketsJSON, original.marketsJSON) || child != c.Seller || row.sellerID != c.ParentSeller || !bytes.Equal(row.marketsJSON, original.marketsJSON) ||
		!bytes.Equal(row.accessCipher, original.accessCipher) || row.expires == nil || original.expires == nil ||
		!row.expires.Equal(*original.expires) || !row.expires.After(time.Now()) {
		return ErrListingAuthorizationChanged
	}
	var markets []Marketplace
	if json.Unmarshal(row.marketsJSON, &markets) != nil {
		return ErrListingAuthorizationChanged
	}
	matches := 0
	for _, market := range markets {
		if market.SiteID == c.Scope.Site && market.LogisticType == c.Scope.Logistic {
			if market.UserID.String() != c.Seller {
				return ErrListingAuthorizationChanged
			}
			matches++
		}
	}
	if matches != 1 {
		return ErrListingAuthorizationChanged
	}
	return nil
}

func (s *Service) orderListingCached(ctx context.Context, c orderListingBackfillClaim) (bool, error) {
	var found bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_published_listings
 WHERE store_id=$1::uuid AND site_id=$2 AND logistic_type=$3 AND listing_id=$4 AND details->>'seller_id'=$5)`,
		c.Store, c.Scope.Site, c.Scope.Logistic, c.ItemID, c.Seller).Scan(&found)
	return found, err
}

// Reuse the existing two listing-worker execution slots. One claim handles
// one GET at most; the caller alternates queue priorities so neither starves.
func (s *Service) runOrderListingBackfillStep(parent context.Context) (worked bool, err error) {
	if err := parent.Err(); err != nil {
		return false, err
	}
	claimCtx, stop := context.WithTimeout(context.WithoutCancel(parent), listingWorkerPersistReserve)
	c, e := s.claimOrderListingBackfill(claimCtx)
	stop()
	if errors.Is(e, pgx.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	defer func() {
		if parent.Err() != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(parent), listingWorkerPersistReserve)
			defer cancel()
			_ = s.finishOrderListingBackfill(cleanup, c, "retry_wait", "worker_shutdown", time.Second, false)
		}
	}()
	if e = parent.Err(); e != nil {
		return true, e
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	ctx = withStoreOperationScope(withListingWorkerRequestGate(ctx), c.Owner, c.Store, false)
	row, auth, e := s.authorizeListingTask(ctx, c.listingTaskClaim)
	if e != nil {
		return true, s.finishOrderListingFailure(parent, c, e, "", nil)
	}
	return true, s.runAuthorizedOrderListingBackfill(ctx, parent, c, row, auth)
}

// The independently obtained token and row must describe the same authorization.
func (s *Service) runAuthorizedOrderListingBackfill(ctx, parent context.Context, c orderListingBackfillClaim, row tokenSnapshot, auth AuthorizedStore) error {
	if e := s.checkOrderListingReadPermit(ctx, c, row, auth); e != nil {
		return s.finishOrderListingFailure(parent, c, e, "", nil)
	}
	exists, e := s.orderListingCached(ctx, c)
	if e != nil {
		return e
	}
	if exists && c.RefreshAfter == nil {
		return s.persistOrderListingBackfill(ctx, c, row, nil)
	}
	ctx = context.WithValue(ctx, listingReadPermitKey{}, listingReadPermit(func(ctx context.Context) error {
		return s.checkOrderListingReadPermit(ctx, c, row, auth)
	}))
	var timing listingGETTiming
	detail, reason, e := s.fetchListingDetail(ctx, auth.AccessToken, c.Seller, c.Scope, c.ItemID, &timing)
	if e != nil {
		return s.finishOrderListingFailure(parent, c, e, reason, &timing)
	}
	if detail.Logistic == "" {
		for _, market := range auth.Markets {
			if market.SiteID == c.Scope.Site && market.UserID.String() == c.Seller && market.LogisticType != c.Scope.Logistic {
				return s.finishOrderListingFailure(parent, c, ErrListingIdentity, "detail_logistic_unverified", &timing)
			}
		}
	}
	if c.RefreshAfter != nil {
		var updated time.Time
		if detail.LastUpdated != nil {
			updated, _ = time.Parse(time.RFC3339, *detail.LastUpdated)
		}
		if updated.Before(*c.RefreshAfter) {
			if c.Failures+1 >= maxOrderListingBackfillFailures {
				return s.finishOrderListingBackfill(parent, c, "failed", "listing_before_notice", 0, true)
			}
			return s.finishOrderListingBackfill(parent, c, "retry_wait", "listing_before_notice", listingRetryDelay(c.Failures, ""), true)
		}
	}
	return s.persistOrderListingBackfill(ctx, c, row, &detail)
}

func (s *Service) finishOrderListingFailure(parent context.Context, c orderListingBackfillClaim, cause error, reason string, timing *listingGETTiming) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	ctx, cancel := context.WithTimeout(parent, listingWorkerPersistReserve)
	defer cancel()
	if errors.Is(cause, ErrStoreOperationsPaused) {
		return s.finishOrderListingBackfill(ctx, c, "retry_wait", "store_paused", time.Second, false)
	}
	if listingBindingUnavailable(cause) {
		return s.finishOrderListingBackfill(ctx, c, "retry_wait", "authorization_changed", time.Second, false)
	}
	var deferred *listingWorkerDeferred
	if errors.As(cause, &deferred) {
		return s.finishOrderListingBackfill(ctx, c, "retry_wait", "listing_request_deferred", deferred.delay, false)
	}
	if permanentListingTaskAuthError(cause) {
		code := listingWorkerErrorCode(cause)
		switch {
		case errors.Is(cause, ErrReauthorizationRequired):
			code = "reauthorization_required"
		case errors.Is(cause, ErrRefreshUnknown):
			code = "refresh_unknown"
		case errors.Is(cause, ErrListingTokenExpired):
			code = "listing_token_expired"
		}
		return s.finishOrderListingBackfill(ctx, c, "failed", code, 0, false)
	}
	if errors.Is(cause, ListingPlatformError(http.StatusNotFound)) {
		return s.finishOrderListingBackfill(ctx, c, "failed", "listing_not_found", 0, false)
	}
	interruption := listingInterruption(cause)
	if reason != "" {
		interruption.Code = reason
	}
	// Auth DB faults can be transient; only confirmed scope/identity and provider
	// business errors are terminal. A finite retry budget also bounds bad payloads.
	retryable := interruption.Retryable || (timing == nil && reason == "" && !permanentListingTaskAuthError(cause))
	if retryable && c.Failures+1 < maxOrderListingBackfillFailures {
		after := ""
		if timing != nil {
			after = timing.retryAfter
		}
		return s.finishOrderListingBackfill(ctx, c, "retry_wait", interruption.Code, listingRetryDelay(c.Failures, after), true)
	}
	return s.finishOrderListingBackfill(ctx, c, "failed", interruption.Code, 0, true)
}

func (s *Service) finishOrderListingBackfill(ctx context.Context, c orderListingBackfillClaim, state, code string, delay time.Duration, countFailure bool) error {
	if state == "retry_wait" {
		delay = max(delay, time.Second)
	}
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_order_listing_backfills SET state=$3,error_code=$4,
 next_due_at=clock_timestamp()+($5::double precision*interval '1 millisecond'),
 failures=failures+CASE WHEN $6::boolean THEN 1 ELSE 0 END,
 finished_at=CASE WHEN $3 IN ('completed','failed') THEN clock_timestamp() ELSE NULL END,
 lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
 WHERE id=$1::uuid AND lease_token=$2::uuid AND lease_until>clock_timestamp() AND state='running'`,
		c.ID, c.LeaseToken, state, code, delay.Milliseconds(), countFailure)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	return nil
}

// Orders only fill missing rows. Verified change notices request a fresh snapshot.
func (s *Service) persistOrderListingBackfill(ctx context.Context, c orderListingBackfillClaim, row tokenSnapshot, detail *listingDetail) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockListingTaskScope(ctx, tx, c.Owner, c.Store, row); err != nil {
		return err
	}
	var leased string
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.meli_order_listing_backfills
 WHERE id=$1::uuid AND lease_token=$2::uuid AND lease_until>clock_timestamp()
 AND state='running' AND owner_user_id=$3::uuid AND store_id=$4::uuid
 AND parent_seller_id=$5 AND seller_id=$6 AND site_id=$7 AND logistic_type=$8 AND listing_id=$9 FOR UPDATE`,
		c.ID, c.LeaseToken, c.Owner, c.Store, c.ParentSeller, c.Seller, c.Scope.Site, c.Scope.Logistic, c.ItemID).Scan(&leased)
	if errors.Is(err, pgx.ErrNoRows) {
		return errListingTaskLease
	}
	if err != nil {
		return err
	}
	snapshotRejected := false
	if detail != nil && c.RefreshAfter != nil {
		err = saveListingDetail(ctx, tx, c.Store, c.Scope, detail)
		snapshotRejected = errors.Is(err, errListingSnapshotNotApplied)
		if err != nil && !snapshotRejected {
			return err
		}
	} else if detail != nil {
		raw, e := json.Marshal(detail)
		if e != nil {
			return e
		}
		_, err = tx.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
  VALUES($1::uuid,$2,$3,$4,$5::jsonb) ON CONFLICT DO NOTHING`,
			c.Store, c.Scope.Site, c.Scope.Logistic, c.ItemID, string(raw))
		if err != nil {
			return err
		}
	}
	var exists bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_published_listings
 WHERE store_id=$1::uuid AND site_id=$2 AND logistic_type=$3 AND listing_id=$4 AND details->>'seller_id'=$5)`,
		c.Store, c.Scope.Site, c.Scope.Logistic, c.ItemID, c.Seller).Scan(&exists); err != nil {
		return err
	}
	state, code := "completed", ""
	if !exists {
		state, code = "failed", "listing_cache_scope_conflict"
	} else if snapshotRejected {
		// An older cached row does not acknowledge this refresh.
		state, code = "failed", "listing_snapshot_not_applied"
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_order_listing_backfills SET state=$3,error_code=$4,
 finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
 WHERE id=$1::uuid AND lease_token=$2::uuid AND lease_until>clock_timestamp()`, c.ID, c.LeaseToken, state, code)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	return tx.Commit(ctx)
}
