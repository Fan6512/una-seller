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
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrCopyRequestConflict = errors.New("copy request id already used with different selection")
	errCopyLeaseLost       = errors.New("copy task lease lost")
	errCopyPersistRetry    = errors.New("copy persistence retry")
	errCopyPersistReview   = errors.New("copy persistence requires review")
)

type copyTask struct {
	ID, Owner, Store, Merchant, Child, Item, Lease string
	ErrorCode                                      string
	Scope                                          ListingScope
	Checkpoint                                     []byte
	Failures, Attempts                             int
}

type copyTaskResult struct {
	ID, State string
	ProductID *string
}

type copyTaskReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// A replay belongs to the account and original explicit selection, not to
// the current authorization or seller mapping of the source store.
// A task-kind mismatch intentionally shares the conflict result rather than
// 404, so a request UUID cannot reveal another task kind's existence.
func readCopyRequest(ctx context.Context, q copyTaskReader, owner, store, request string, scope ListingScope, item string) (copyTaskResult, error) {
	var result copyTaskResult
	var matches bool
	err := q.QueryRow(ctx, `SELECT id::text,state,product_id::text,
 (task_kind='single_copy' AND store_id=$3::uuid AND site_id=$4 AND logistic_type=$5 AND item_id=$6)
 FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND request_id=$2::uuid`,
		owner, request, store, scope.Site, scope.Logistic, item).Scan(&result.ID, &result.State, &result.ProductID, &matches)
	if err != nil {
		return copyTaskResult{}, err
	}
	if !matches {
		return copyTaskResult{}, ErrCopyRequestConflict
	}
	return result, nil
}

// Only an authenticated, explicit request creates a task. The UUID is an
// idempotency key for this request, not a source-product uniqueness key.
func (s *Service) enqueueCopyTask(ctx context.Context, owner, store, request string, scope ListingScope, item string) (copyTaskResult, error) {
	if !validUUID(owner) || !validUUID(store) || !validUUID(request) || !listingID.MatchString(item) ||
		!strings.HasPrefix(item, scope.Site) || scope.Site == "CBT" || scope.Logistic == "" {
		return copyTaskResult{}, ErrListingIdentity
	}
	var tx pgx.Tx
	q := copyTaskReader(s.db)
	if p := s.copyWorkerAccess; p != nil {
		var err error
		tx, err = s.db.Begin(ctx)
		if err != nil {
			return copyTaskResult{}, err
		}
		defer tx.Rollback(ctx)
		if err := p.lockExecution(ctx, tx, true, ErrCopyTasksDisabled); err != nil {
			// This invocation cannot have enqueued: no INSERT has been attempted.
			// An earlier invocation of the same UUID can still have committed.
			return copyTaskResult{}, errors.Join(ErrCopyAdmissionUnavailable, err)
		}
		ids := []string{store}
		var priorStore, kind string
		err = tx.QueryRow(ctx, "SELECT store_id::text,task_kind FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND request_id=$2::uuid", owner, request).Scan(&priorStore, &kind)
		if err == nil {
			if kind != "single_copy" {
				return copyTaskResult{}, ErrCopyTaskNotFound
			}
			ids = append(ids, priorStore)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return copyTaskResult{}, err
		}
		if err := p.lockStoresMode(ctx, tx, owner, ids, ErrCopyTaskNotFound, true); err != nil {
			return copyTaskResult{}, err
		}
		q = tx
	}
	result, err := readCopyRequest(ctx, q, owner, store, request, scope, item)
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	row, child, err := listingScopeFromReader(ctx, q, owner, store, scope)
	if err != nil {
		return copyTaskResult{}, err
	}
	if row.operationsPaused {
		return copyTaskResult{}, ErrStoreOperationsPaused
	}
	if row.marketsStatus != "verified" {
		return copyTaskResult{}, ErrListingAuthorizationChanged
	}
	if row.expires == nil || !row.expires.After(time.Now().Add(importSegmentMinTokenLifetime)) {
		return copyTaskResult{}, ErrListingTokenExpired
	}
	if tx == nil {
		tx, err = s.db.Begin(ctx)
		if err != nil {
			return copyTaskResult{}, err
		}
		defer tx.Rollback(ctx)
	}
	if err := lockCopyStore(ctx, tx, owner, store, row, importSegmentMinTokenLifetime); err != nil {
		return copyTaskResult{}, err
	}
	if err := checkLockedStoreOperations(ctx, tx, owner, store); err != nil {
		return copyTaskResult{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO app.meli_copy_tasks(owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5,$6,$7,$8,'single_copy') ON CONFLICT(owner_user_id,request_id) DO NOTHING`, owner, request, store, row.sellerID, child, scope.Site, scope.Logistic, item)
	if err != nil {
		return copyTaskResult{}, err
	}
	if s.copyWorkerAccess != nil {
		var winnerStore, winnerKind string
		if err := tx.QueryRow(ctx, "SELECT store_id::text,task_kind FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND request_id=$2::uuid", owner, request).Scan(&winnerStore, &winnerKind); err != nil {
			return copyTaskResult{}, err
		}
		if winnerKind != "single_copy" || !strings.EqualFold(winnerStore, store) {
			return copyTaskResult{}, ErrCopyTaskNotFound
		}
	}
	result, err = readCopyRequest(ctx, tx, owner, store, request, scope, item)
	if err != nil {
		return copyTaskResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return copyTaskResult{}, err
	}
	return result, nil
}

func lockCopyStore(ctx context.Context, tx pgx.Tx, owner, store string, row tokenSnapshot, minValidity time.Duration) error {
	if err := checkWorkerAccess(ctx, owner, store); err != nil {
		return err
	}
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected' AND marketplaces_status='verified'
 AND access_token_ciphertext=$4 AND marketplaces=$5::jsonb AND access_token_expires_at=$6
 AND access_token_expires_at>clock_timestamp()+$7*interval '1 second' FOR UPDATE`, store, owner, row.sellerID, row.accessCipher, string(row.marketsJSON), row.expires, minValidity.Seconds()).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrListingAuthorizationChanged
	}
	return err
}

const maxCopyFailures = 5

// D3.5A: the single-copy claim path is not a generic batch claim.
// Batch kinds remain unclaimable until their complete fenced handlers exist.
func (s *Service) claimCopyTask(ctx context.Context) (copyTask, error) {
	var c copyTask
	var state string
	// A crashed or DB-unreachable worker cannot record its failure. Charge
	// the expired lease once on reclaim; the fifth failure closes the task
	// without making another provider request. Normal UPTIN/429/segment releases
	// are retry_wait, not expired leases, and do not consume this budget.
	err := s.copyWorkerMutationRow(ctx, func(q copyTaskReader) error {
		var candidate *string
		if p := workerAccess(ctx); p != nil {
			tx, ok := q.(pgx.Tx)
			if !ok {
				return ErrCopyTasksDisabled
			}
			var id, owner, store string
			err := tx.QueryRow(ctx, `SELECT t.id::text,t.owner_user_id::text,t.store_id::text
 FROM app.meli_copy_tasks t JOIN app.meli_store_connections s ON s.id=t.store_id AND s.owner_user_id=t.owner_user_id
 WHERE t.task_kind='single_copy' AND s.operations_enabled AND (t.owner_user_id::text||'/'||t.store_id::text)=ANY($1::text[])
 AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp()) OR (t.state='running' AND t.lease_until<=clock_timestamp()))
 ORDER BY t.next_due_at,t.id LIMIT 1`, p.keys).Scan(&id, &owner, &store)
			if err != nil {
				return err
			}
			if err := p.lockStores(ctx, tx, owner, []string{store}, ErrListingAuthorizationChanged); err != nil {
				return err
			}
			candidate = &id
		}
		return q.QueryRow(ctx, `WITH candidate AS (
 SELECT id,state='running' AS expired,
 (state='running' AND failures+1 >= $1) AS exhausted,
 (error_code='uptin_migrating' AND created_at+interval '24 hours'<=clock_timestamp()) AS migration_expired
 FROM app.meli_copy_tasks t0 WHERE task_kind='single_copy' AND ($2::uuid IS NULL OR id=$2::uuid) AND
 NOT EXISTS (SELECT 1 FROM app.meli_store_connections c WHERE c.id=t0.store_id AND c.owner_user_id=t0.owner_user_id AND NOT c.operations_enabled) AND
 ((state IN ('queued','retry_wait') AND next_due_at<=clock_timestamp()) OR
 (state='running' AND lease_until<=clock_timestamp()))
 ORDER BY next_due_at,id LIMIT 1 FOR UPDATE SKIP LOCKED)
 -- Keep the outer kind predicate as a second write guard even though the
 -- candidate CTE already filters it; this prevents a later CTE edit from
 -- widening the UPDATE to batch rows.
 UPDATE app.meli_copy_tasks t SET
 state=CASE WHEN c.exhausted OR c.migration_expired THEN 'needs_review' ELSE 'running' END,
 lease_token=CASE WHEN c.exhausted OR c.migration_expired THEN NULL ELSE gen_random_uuid() END,
 lease_until=CASE WHEN c.exhausted OR c.migration_expired THEN NULL ELSE clock_timestamp()+interval '120 seconds' END,
 attempts=attempts+CASE WHEN c.exhausted OR c.migration_expired THEN 0 ELSE 1 END,
 failures=failures+CASE WHEN c.expired THEN 1 ELSE 0 END,
 checkpoint=CASE WHEN c.exhausted OR c.migration_expired THEN NULL ELSE t.checkpoint END,
 error_code=CASE WHEN c.migration_expired THEN 'uptin_migration_deadline' WHEN c.exhausted THEN 'retry_exhausted' ELSE t.error_code END,
 finished_at=CASE WHEN c.exhausted OR c.migration_expired THEN clock_timestamp() ELSE NULL END,
 updated_at=clock_timestamp()
 FROM candidate c WHERE t.id=c.id AND t.task_kind='single_copy'
 RETURNING t.id::text,t.owner_user_id::text,t.store_id::text,t.merchant_id,t.child_seller_id,t.item_id,
 COALESCE(t.lease_token::text,''),t.site_id,t.logistic_type,t.checkpoint,t.failures,t.attempts,t.error_code,t.state`, maxCopyFailures, candidate).Scan(&c.ID, &c.Owner, &c.Store, &c.Merchant, &c.Child, &c.Item, &c.Lease, &c.Scope.Site, &c.Scope.Logistic, &c.Checkpoint, &c.Failures, &c.Attempts, &c.ErrorCode, &state)
	})
	if err == nil && state == "needs_review" {
		return copyTask{}, pgx.ErrNoRows
	}
	return c, err
}

func lockCopyLease(ctx context.Context, tx pgx.Tx, c copyTask) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_tasks
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND task_kind='single_copy' AND lease_token=$3::uuid AND state='running'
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
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if candidate.Source.Key.Owner != c.Owner || candidate.Source.Key.Merchant != c.Merchant || row.sellerID != c.Merchant {
		return "", ErrListingIdentity
	}
	if err := lockCopyStore(ctx, tx, c.Owner, c.Store, row, 0); err != nil {
		return "", err
	}
	if err := lockCopyLease(ctx, tx, c); err != nil {
		return "", err
	}
	id, err := insertCopyProduct(ctx, tx, c, candidate, "", "")
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, nil
}

// Both copy paths use the same SKU and media conversion. The surrounding
// transaction owns authorization, group evidence and the final commit.
func insertCopyProduct(ctx context.Context, tx pgx.Tx, c copyTask, candidate importProductCandidate, batchID, groupID string) (string, error) {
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
	if _, err := tx.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,variant_key,position,source_url,state,copy_error_code)
 SELECT $1::uuid,$2::uuid,r."VariantID",r."Position",NULLIF(r."URL",''),
 CASE WHEN r."URL"='' THEN 'failed' ELSE 'pending' END,
 CASE WHEN r."URL"='' THEN 'source_missing' ELSE '' END
 FROM jsonb_to_recordset($3::jsonb) AS r("VariantID" text,"Position" integer,"URL" text)`, c.Owner, product.ID, string(images)); err != nil {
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
 image_plan=$5::jsonb,review=$6::jsonb,publication_blocked=true,checkpoint=NULL,identity_recovery_state=NULL,
 lease_token=NULL,lease_until=NULL,error_code='',finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND state='running' AND lease_token=$3::uuid AND lease_until>clock_timestamp()
 AND (($7::text='' AND task_kind='single_copy') OR (task_kind='batch_group_copy' AND batch_group_id=NULLIF($7,'')::uuid
 AND batch_id=NULLIF($8,'')::uuid AND settlement_reason IS NULL AND identity_recovery_state='pending'
 AND EXISTS (SELECT 1 FROM app.meli_copy_batch_group_evidence e WHERE e.owner_user_id=$2 AND e.batch_id=NULLIF($8,'')::uuid AND e.group_id=NULLIF($7,'')::uuid)))`,
		c.ID, c.Owner, c.Lease, product.ID, string(images), string(issues), groupID, batchID)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errCopyLeaseLost
	}
	return product.ID, nil
}

func (s *Service) finishCopyStep(ctx context.Context, c copyTask, row tokenSnapshot, next []byte, cause error) error {
	ctx, cancel := copyWorkerLocalCleanupContext(ctx, 5*time.Second)
	defer cancel()
	state, code, delay, failures := "needs_review", "source_review", time.Duration(0), c.Failures+1
	var remote ListingPlatformError
	migrationDelay, migrationWaiting := importMigrationWaitDelay(cause, time.Now())
	switch {
	case migrationWaiting:
		// Discard the old source evidence: migration can change selected
		// membership. The durable task due time owns the bounded wait.
		state, code, delay, next, failures = "retry_wait", "uptin_migrating", max(migrationDelay, importMigrationPollBackoff(c.Attempts)), nil, c.Failures
		if delay > importMigrationLifetime {
			state, code, delay = "needs_review", "uptin_migration_deadline", 0
		}
	case errors.Is(cause, errCopyPersistReview):
		state, code = "needs_review", "persistence_review"
	case errors.Is(cause, errCopyPersistRetry):
		state, code, delay = "retry_wait", "persistence_retry", time.Minute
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
	if failures >= maxCopyFailures && state == "retry_wait" {
		state, code = "needs_review", "retry_exhausted"
	}
	if state == "needs_review" {
		next = nil
	}
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if copyWorkerEpochFromContext(ctx) != nil {
		if err := lockCopyWorkerSingleStore(ctx, tx, c); err != nil {
			return err
		}
	}
	if len(next) > 0 {
		if err := lockCopyStore(ctx, tx, c.Owner, c.Store, row, 0); err != nil {
			if !errors.Is(err, ErrListingAuthorizationChanged) {
				return err
			}
			state, code, next = "needs_review", "authorization_changed", nil
		}
	}
	if err := lockCopyLease(ctx, tx, c); err != nil {
		return err
	}
	// Once a task enters UPTIN wait, keep its 24h wall-clock budget active
	// across later retryable failures (429, transient reads, cancellation,
	// checkpoint-budget yields). Otherwise overwriting error_code would
	// accidentally reset the migration deadline.
	migrationBudgetActive := migrationWaiting || c.ErrorCode == "uptin_migrating"
	if migrationBudgetActive && state == "retry_wait" {
		code = "uptin_migrating"
	}
	// Use the persisted creation time, not a process-local timer. If the
	// provider delay cannot fit, stop automatic work instead of shortening it.
	if migrationBudgetActive && state == "retry_wait" {
		var fits bool
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp()+$2*interval '1 second'<created_at+interval '24 hours'
 FROM app.meli_copy_tasks WHERE id=$1::uuid AND task_kind='single_copy'`, c.ID, delay.Seconds()).Scan(&fits); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errCopyLeaseLost
			}
			return err
		}
		if !fits {
			state, code, delay, next = "needs_review", "uptin_migration_deadline", 0, nil
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET state=$4,error_code=$5,checkpoint=$6,failures=$7,
 next_due_at=clock_timestamp()+$8*interval '1 second',lease_token=NULL,lease_until=NULL,
 finished_at=CASE WHEN $4='needs_review' THEN clock_timestamp() ELSE NULL END,updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND task_kind='single_copy' AND lease_token=$3::uuid AND lease_until>clock_timestamp()`,
		c.ID, c.Owner, c.Lease, state, code, next, failures, delay.Seconds())
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errCopyLeaseLost
	}
	return tx.Commit(ctx)
}

// Resolve a persistence error only after the failed transaction has ended.
// A lost COMMIT response is not evidence of failure. The fenced state write
// is safe even if the outcome changes between this read and the update.
func (s *Service) resolveCopyCompletion(ctx context.Context, c copyTask, row tokenSnapshot, cause error) error {
	check, cancel := copyWorkerCleanupContext(ctx, 5*time.Second)
	defer cancel()
	var state string
	var lease *string
	if err := s.db.QueryRow(check, `SELECT state,lease_token::text FROM app.meli_copy_tasks
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND task_kind='single_copy'`, c.ID, c.Owner).Scan(&state, &lease); err != nil {
		// No authoritative readback. Leave the lease for bounded reclaim.
		return errors.Join(cause, err)
	}
	if state == "completed" {
		return nil
	}
	if state != "running" || lease == nil || *lease != c.Lease {
		return errCopyLeaseLost
	}
	classified := cause
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(cause, ErrListingAuthorizationChanged), errors.Is(cause, ErrImportConversionReview), errors.Is(cause, ErrListingIdentity), errors.Is(cause, ErrListingTokenExpired):
		// Existing source and authorization review codes.
	case errors.Is(cause, collections.ErrIndependentCopyInvalid),
		errors.As(cause, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23")):
		classified = errCopyPersistReview
	default:
		classified = errCopyPersistRetry
	}
	if err := s.finishCopyStep(ctx, c, row, nil, classified); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// One cancellable step; the opt-in scheduler owns the parent context.
func (s *Service) runCopyTaskStep(parent context.Context) (bool, error) {
	parent = withImportSourceLane(parent, importSourceLaneSingle)
	ctx, cancel := copyWorkerStepContext(parent)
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
		cleanup, stop := copyWorkerLocalCleanupContext(ctx, 5*time.Second)
		defer stop()
		_, _ = s.copyWorkerSingleMutationExec(cleanup, c, `UPDATE app.meli_copy_tasks SET state='retry_wait',
 lease_token=NULL,lease_until=NULL,next_due_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND task_kind='single_copy' AND state='running' AND lease_token=$3::uuid AND lease_until>clock_timestamp()`, c.ID, c.Owner, c.Lease)
	}()
	row, child, err := s.listingScope(ctx, c.Owner, c.Store, c.Scope)
	if row.operationsPaused && err == nil {
		err = ErrStoreOperationsPaused
	}
	if err == nil && (row.sellerID != c.Merchant || child != c.Child || row.marketsStatus != "verified") {
		err = ErrListingAuthorizationChanged
	}
	var next []byte
	if err == nil {
		var candidate importProductCandidate
		readCtx := ctx
		if copyWorkerEpochFromContext(ctx) != nil {
			readCtx = context.WithValue(ctx, copyWorkerSingleTaskKey{}, c)
		}
		if start, ok := readCtx.Value(copyWorkerStepStartKey{}).(time.Time); ok {
			bounded, stop := context.WithDeadline(readCtx, start.Add(copyWorkerReadLimit))
			candidate, next, err = s.readImportProductSegment(bounded, c.Owner, c.Store, c.Scope, c.Item, c.Checkpoint)
			stop()
		} else {
			candidate, next, err = s.readImportProductSegment(readCtx, c.Owner, c.Store, c.Scope, c.Item, c.Checkpoint)
		}
		if err == nil {
			_, err = s.completeCopyTask(ctx, c, row, candidate)
			if err != nil && parent.Err() == nil {
				err = s.resolveCopyCompletion(ctx, c, row, err)
			}
			return true, err
		}
	}
	if errors.Is(err, ErrStoreOperationsPaused) {
		// No permanent authorization loss or provider failure: keep the
		// checkpoint, original deadline reason and all existing evidence.
		cleanup, stop := copyWorkerLocalCleanupContext(ctx, 5*time.Second)
		defer stop()
		tag, releaseErr := s.copyWorkerSingleMutationExec(cleanup, c, `UPDATE app.meli_copy_tasks SET state='retry_wait',
 lease_token=NULL,lease_until=NULL,next_due_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND task_kind='single_copy' AND state='running' AND lease_token=$3::uuid AND lease_until>clock_timestamp()`, c.ID, c.Owner, c.Lease)
		if releaseErr != nil {
			return true, releaseErr
		}
		if tag.RowsAffected() != 1 {
			return true, errCopyLeaseLost
		}
		return true, nil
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
	q := s.db.Exec
	var tx pgx.Tx
	if p := s.copyWorkerAccess; p != nil {
		var err error
		tx, err = s.db.Begin(ctx)
		if err != nil {
			return false, err
		}
		defer tx.Rollback(ctx)
		if err := p.lock(ctx, tx, false, ErrCopyTasksDisabled); err != nil {
			return false, err
		}
		if err := p.lockSingle(ctx, tx, owner, id); err != nil {
			return false, err
		}
		q = tx.Exec
	}
	tag, err := q(ctx, `UPDATE app.meli_copy_tasks SET state='cancelled',checkpoint=NULL,
 lease_token=NULL,lease_until=NULL,finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND task_kind='single_copy' AND state IN ('queued','running','retry_wait')`, id, owner)
	if err == nil && tx != nil {
		err = tx.Commit(ctx)
	}
	return tag.RowsAffected() == 1, err
}
