package meli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/jackc/pgx/v5"
)

var (
	ErrCopyRequestConflict = errors.New("copy request id already used with different selection")
	errCopyLeaseLost       = errors.New("copy task lease lost")
)

type copyTask struct {
	ID, Owner, Store, Merchant, Child, Item, Lease string
	Scope                                          ListingScope
	Checkpoint                                     []byte
	Failures                                       int
}

type copyTaskResult struct {
	ID, State string
	ProductID *string
}

// Only an authenticated, explicit request creates a task. The UUID is an
// idempotency key for this request, not a source-product uniqueness key.
func (s *Service) enqueueCopyTask(ctx context.Context, owner, store, request string, scope ListingScope, item string) (copyTaskResult, error) {
	if !validUUID(owner) || !validUUID(store) || !validUUID(request) || !listingID.MatchString(item) ||
		!strings.HasPrefix(item, scope.Site) || scope.Site == "CBT" || scope.Logistic == "" {
		return copyTaskResult{}, ErrListingIdentity
	}
	row, child, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return copyTaskResult{}, err
	}
	if row.marketsStatus != "verified" || row.expires == nil || !row.expires.After(time.Now()) {
		return copyTaskResult{}, ErrListingAuthorizationChanged
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return copyTaskResult{}, err
	}
	defer tx.Rollback(ctx)
	if err := lockCopyStore(ctx, tx, owner, store, row); err != nil {
		return copyTaskResult{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO app.meli_copy_tasks(owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5,$6,$7,$8) ON CONFLICT(owner_user_id,request_id) DO NOTHING`, owner, request, store, row.sellerID, child, scope.Site, scope.Logistic, item)
	if err != nil {
		return copyTaskResult{}, err
	}
	var result copyTaskResult
	var existingStore, merchant, existingChild, site, logistic, selected string
	err = tx.QueryRow(ctx, `SELECT id::text,state,product_id::text,store_id::text,merchant_id,child_seller_id,site_id,logistic_type,item_id
 FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND request_id=$2::uuid`, owner, request).Scan(&result.ID, &result.State, &result.ProductID, &existingStore, &merchant, &existingChild, &site, &logistic, &selected)
	if err != nil {
		return copyTaskResult{}, err
	}
	if existingStore != store || merchant != row.sellerID || existingChild != child || site != scope.Site || logistic != scope.Logistic || selected != item {
		return copyTaskResult{}, ErrCopyRequestConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return copyTaskResult{}, err
	}
	return result, nil
}

func lockCopyStore(ctx context.Context, tx pgx.Tx, owner, store string, row tokenSnapshot) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected' AND marketplaces_status='verified'
 AND access_token_ciphertext=$4 AND marketplaces=$5::jsonb AND access_token_expires_at=$6
 AND access_token_expires_at>clock_timestamp() FOR UPDATE`, store, owner, row.sellerID, row.accessCipher, string(row.marketsJSON), row.expires).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrListingAuthorizationChanged
	}
	return err
}

func (s *Service) claimCopyTask(ctx context.Context) (copyTask, error) {
	var c copyTask
	err := s.db.QueryRow(ctx, `WITH candidate AS (
 SELECT id FROM app.meli_copy_tasks WHERE
 ((state IN ('queued','retry_wait') AND next_due_at<=clock_timestamp()) OR
 (state='running' AND lease_until<=clock_timestamp()))
 ORDER BY next_due_at,id LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE app.meli_copy_tasks t SET state='running',lease_token=gen_random_uuid(),
 lease_until=clock_timestamp()+interval '120 seconds',attempts=attempts+1,updated_at=clock_timestamp()
 FROM candidate c WHERE t.id=c.id
 RETURNING t.id::text,t.owner_user_id::text,t.store_id::text,t.merchant_id,t.child_seller_id,t.item_id,
 t.lease_token::text,t.site_id,t.logistic_type,t.checkpoint,t.failures`).Scan(&c.ID, &c.Owner, &c.Store, &c.Merchant, &c.Child, &c.Item, &c.Lease, &c.Scope.Site, &c.Scope.Logistic, &c.Checkpoint, &c.Failures)
	return c, err
}

func lockCopyLease(ctx context.Context, tx pgx.Tx, c copyTask) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_tasks
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND lease_token=$3::uuid AND state='running'
 AND lease_until>clock_timestamp() AND store_id=$4::uuid AND merchant_id=$5 AND child_seller_id=$6
 AND site_id=$7 AND logistic_type=$8 AND item_id=$9 FOR UPDATE`, c.ID, c.Owner, c.Lease,
		c.Store, c.Merchant, c.Child, c.Scope.Site, c.Scope.Logistic, c.Item).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return errCopyLeaseLost
	}
	return err
}

// The result and ordered image handoff are committed with the new product.
// Nonempty, syntactically valid source URLs also get pending media_refs.
// Unresolved slots remain in the plan/review; no source URL proves readiness.
type copyPendingImage struct {
	VariantID string
	Position  int
	URL       string
}

func (s *Service) completeCopyTask(ctx context.Context, c copyTask, row tokenSnapshot, candidate importProductCandidate) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if candidate.Source.Key.Owner != c.Owner || candidate.Source.Key.Merchant != c.Merchant || row.sellerID != c.Merchant {
		return "", ErrListingIdentity
	}
	if err := lockCopyStore(ctx, tx, c.Owner, c.Store, row); err != nil {
		return "", err
	}
	if err := lockCopyLease(ctx, tx, c); err != nil {
		return "", err
	}
	product, err := collections.InsertIndependentCopy(ctx, tx, c.Owner, candidate.Product)
	if err != nil {
		return "", err
	}
	plan := []copyPendingImage{}
	seen := make(map[struct {
		VariantID string
		Position  int
	}]bool, len(candidate.Images))
	for _, slot := range candidate.Images {
		key := ""
		if slot.Variant < -1 || slot.Position < 0 || (slot.Variant < 0 && slot.Position >= 60) || (slot.Variant >= 0 && slot.Position >= 30) {
			return "", ErrImportConversionReview
		}
		if slot.Variant >= 0 {
			if product.ListingFields.Variants == nil || slot.Variant >= len(*product.ListingFields.Variants) {
				return "", ErrImportConversionReview
			}
			key = (*product.ListingFields.Variants)[slot.Variant].VariantID
		}
		coord := struct {
			VariantID string
			Position  int
		}{key, slot.Position}
		if seen[coord] {
			return "", ErrImportConversionReview
		}
		seen[coord] = true
		if slot.URL != "" {
			if importPictureURL(importPicture{SecureURL: slot.URL}) != slot.URL {
				return "", ErrImportConversionReview
			}
		}
		plan = append(plan, copyPendingImage{key, slot.Position, slot.URL})
	}
	images, err := json.Marshal(plan)
	if err != nil {
		return "", err
	}
	// One bounded INSERT, rather than up to 3,060 database round trips.
	if _, err := tx.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,variant_key,position,source_url,state)
 SELECT $1::uuid,$2::uuid,r."VariantID",r."Position",r."URL",'pending'
 FROM jsonb_to_recordset($3::jsonb) AS r("VariantID" text,"Position" integer,"URL" text)
 WHERE r."URL" <> ''`, c.Owner, product.ID, string(images)); err != nil {
		return "", err
	}
	review := candidate.Review
	if review == nil {
		review = []importConversionIssue{}
	}
	issues, err := json.Marshal(review)
	if err != nil {
		return "", err
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='completed',product_id=$4::uuid,
 image_plan=$5::jsonb,review=$6::jsonb,publication_blocked=true,checkpoint=NULL,
 lease_token=NULL,lease_until=NULL,error_code='',finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND lease_token=$3::uuid AND lease_until>clock_timestamp()`,
		c.ID, c.Owner, c.Lease, product.ID, string(images), string(issues))
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errCopyLeaseLost
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return product.ID, nil
}

func (s *Service) finishCopyStep(ctx context.Context, c copyTask, row tokenSnapshot, next []byte, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	state, code, delay, failures := "needs_review", "source_review", time.Duration(0), c.Failures+1
	var remote ListingPlatformError
	switch {
	case errors.Is(cause, ErrImportSourceBudgetExceeded):
		state, code, delay, failures = "retry_wait", "segment_pending", time.Second, c.Failures
	case errors.Is(cause, context.Canceled):
		state, code, delay, failures = "retry_wait", "interrupted", time.Second, c.Failures
	case errors.As(cause, &remote) && int(remote) == http.StatusTooManyRequests:
		state, code, delay, failures = "retry_wait", "rate_limited", importSourceDefaultCooldown, c.Failures
		var p importSelectedCheckpoint
		if json.Unmarshal(next, &p) == nil && p.RetryUntil.After(time.Now()) {
			delay = max(delay, time.Until(p.RetryUntil))
		}
	case errors.Is(cause, ErrImportSelectionChanged), errors.Is(cause, ErrImportCheckpointExpired):
		state, code, delay = "retry_wait", "restart_source", time.Second
		next = nil
	case errors.Is(cause, ErrListingAuthorizationChanged), errors.Is(cause, ErrStoreNotFound), errors.Is(cause, ErrSiteNotAuthorized), errors.Is(cause, ErrListingTokenExpired):
		state, code = "needs_review", "authorization_changed"
	case importSegmentRetryable(cause):
		state, code, delay = "retry_wait", "transient", time.Minute
	}
	if failures >= 5 && state == "retry_wait" {
		state, code = "needs_review", "retry_exhausted"
	}
	if state == "needs_review" {
		next = nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if len(next) > 0 {
		if err := lockCopyStore(ctx, tx, c.Owner, c.Store, row); err != nil {
			if !errors.Is(err, ErrListingAuthorizationChanged) {
				return err
			}
			state, code, next = "needs_review", "authorization_changed", nil
		}
	}
	if err := lockCopyLease(ctx, tx, c); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET state=$4,error_code=$5,checkpoint=$6,failures=$7,
 next_due_at=clock_timestamp()+$8*interval '1 second',lease_token=NULL,lease_until=NULL,
 finished_at=CASE WHEN $4='needs_review' THEN clock_timestamp() ELSE NULL END,updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND lease_token=$3::uuid AND lease_until>clock_timestamp()`,
		c.ID, c.Owner, c.Lease, state, code, next, failures, delay.Seconds())
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errCopyLeaseLost
	}
	return tx.Commit(ctx)
}

// One cancellable step; the opt-in scheduler owns the parent context.
func (s *Service) runCopyTaskStep(parent context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 100*time.Second)
	defer cancel()
	c, err := s.claimCopyTask(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// On graceful shutdown release only this claim, preserving any prior
	// checkpoint. Crash recovery still uses the durable lease deadline.
	defer func() {
		if parent.Err() == nil {
			return
		}
		cleanup, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer stop()
		_, _ = s.db.Exec(cleanup, `UPDATE app.meli_copy_tasks SET state='retry_wait',
 lease_token=NULL,lease_until=NULL,next_due_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND state='running' AND lease_token=$3::uuid`, c.ID, c.Owner, c.Lease)
	}()
	row, child, err := s.listingScope(ctx, c.Owner, c.Store, c.Scope)
	if err == nil && (row.sellerID != c.Merchant || child != c.Child || row.marketsStatus != "verified") {
		err = ErrListingAuthorizationChanged
	}
	var next []byte
	if err == nil {
		var candidate importProductCandidate
		candidate, next, err = s.readImportProductSegment(ctx, c.Owner, c.Store, c.Scope, c.Item, c.Checkpoint)
		if err == nil {
			_, err = s.completeCopyTask(ctx, c, row, candidate)
			if errors.Is(err, ErrListingAuthorizationChanged) || errors.Is(err, ErrImportConversionReview) || errors.Is(err, ErrListingIdentity) {
				if finishErr := s.finishCopyStep(ctx, c, row, nil, err); finishErr != nil {
					return true, errors.Join(err, finishErr)
				}
			}
			// On ambiguous DB commit/error, leave the durable lease for
			// recovery; never try a second insert in this invocation.
			return true, err
		}
	}
	if finishErr := s.finishCopyStep(ctx, c, row, next, err); finishErr != nil {
		return true, errors.Join(err, finishErr)
	}
	return true, err
}

func (s *Service) cancelCopyTask(ctx context.Context, owner, id string) (bool, error) {
	if !validUUID(owner) || !validUUID(id) {
		return false, ErrStoreNotFound
	}
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='cancelled',checkpoint=NULL,
 lease_token=NULL,lease_until=NULL,finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND state IN ('queued','running','retry_wait')`, id, owner)
	return tag.RowsAffected() == 1, err
}
