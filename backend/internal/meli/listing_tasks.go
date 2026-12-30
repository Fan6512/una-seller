package meli

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var errListingSnapshotNotApplied = errors.New("listing snapshot not applied")
var errListingTaskLease = errors.New("listing task lease changed")
var ErrListingTaskNotFound = errors.New("listing sync task not found")

const maxListingCursorExpiryRestarts = 3

type listingTaskSchemaQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Requires task t and its store connection c.
const listingTaskCurrentBinding = `c.status='connected' AND ` + listingTaskCurrentMapping

const listingTaskCurrentMapping = `c.unbound_at IS NULL
 AND c.seller_id=t.parent_seller_id
 AND ((t.site_id='CBT' AND t.logistic_type='' AND t.seller_id=c.seller_id)
   OR (c.marketplaces_status='verified'
 AND (SELECT count(*) FROM jsonb_array_elements(CASE WHEN jsonb_typeof(c.marketplaces)='array' THEN c.marketplaces ELSE '[]' END) m
      WHERE m->>'site_id'=t.site_id AND m->>'logistic_type'=t.logistic_type)=1
 AND EXISTS(SELECT FROM jsonb_array_elements(CASE WHEN jsonb_typeof(c.marketplaces)='array' THEN c.marketplaces ELSE '[]' END) m
      WHERE m->>'site_id'=t.site_id AND m->>'logistic_type'=t.logistic_type AND m->>'user_id'=t.seller_id)))`

const listingTaskSchemaPreflightSQL = `SELECT to_regclass('app.meli_listing_tasks') IS NOT NULL
 AND to_regclass('app.meli_listing_variant_archive') IS NOT NULL
 AND EXISTS(SELECT FROM pg_catalog.pg_trigger WHERE tgrelid=to_regclass('app.meli_published_listings')
 AND tgname='meli_listing_variant_archive' AND tgenabled IN ('O','A')
 AND tgfoid=to_regprocedure('app.archive_reassigned_listing_variant()'))
 AND EXISTS(SELECT FROM pg_catalog.pg_class archive WHERE oid=to_regclass('app.meli_listing_variant_archive')
 AND relrowsecurity AND has_table_privilege(oid,'INSERT')
 AND (NOT row_security_active(oid) OR EXISTS(SELECT FROM pg_catalog.pg_policy p
      WHERE p.polrelid=archive.oid AND p.polpermissive AND p.polcmd IN ('a','*')
      AND EXISTS(SELECT FROM unnest(p.polroles) roleid
          WHERE CASE WHEN roleid=0 THEN true ELSE pg_has_role(roleid,'USAGE') END))))
 AND NOT EXISTS (
   SELECT FROM (VALUES
    ('app.meli_published_listings', 'p', ARRAY['store_id','site_id','logistic_type','seller_id','listing_id']),
    ('app.meli_listing_syncs', 'p', ARRAY['store_id','site_id','logistic_type','seller_id']),
    ('app.meli_listing_tasks', 'u', ARRAY['store_id','site_id','logistic_type','seller_id'])
   ) AS required(rel, kind, cols)
   WHERE NOT EXISTS (SELECT FROM pg_catalog.pg_constraint k
    WHERE k.conrelid=to_regclass(required.rel) AND k.contype::text=required.kind
    AND k.convalidated AND NOT k.condeferrable
    AND required.cols=ARRAY(SELECT a.attname::text FROM unnest(k.conkey) WITH ORDINALITY col(attnum,pos)
     JOIN pg_catalog.pg_attribute a ON a.attrelid=k.conrelid AND a.attnum=col.attnum ORDER BY col.pos)))
	AND to_regclass('app.meli_listing_task_items') IS NOT NULL
 AND 4=(SELECT count(*) FROM information_schema.columns WHERE table_schema='app' AND (table_name,column_name,data_type) IN (
 ('meli_listing_task_items','error_code','text'),
 ('meli_listing_tasks','incremental','boolean'),('meli_order_listing_backfills','refresh_after','timestamp with time zone'),
 ('meli_published_listings','checked_at','timestamp with time zone')))
	AND to_regclass('app.meli_order_listing_backfills') IS NOT NULL
	AND to_regclass('app.meli_listing_sync_runs') IS NOT NULL
	AND to_regclass('app.meli_listing_sync_run_tasks') IS NOT NULL
	AND EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_schema='app' AND table_name='meli_listing_tasks'
		AND column_name='incomplete_scan_retries' AND data_type='integer'
	)
	AND EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_schema='app' AND table_name='meli_listing_tasks'
		AND column_name='scroll_id_updated_at'
		AND data_type='timestamp with time zone' AND is_nullable='YES'
	)
	AND EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_schema='app' AND table_name='meli_listing_tasks'
		AND column_name='cursor_expiry_restarts' AND data_type='integer' AND is_nullable='NO'
	)
	AND NOT EXISTS (
		SELECT 1 FROM pg_constraint
		WHERE conrelid=to_regclass('app.meli_listing_tasks') AND contype='c'
		AND pg_get_constraintdef(oid) ILIKE '%scan_restarts%'
		AND (pg_get_constraintdef(oid) ILIKE '%<= 3%' OR pg_get_constraintdef(oid) ILIKE '%BETWEEN 0 AND 3%')
	)`

func checkListingTaskSchema(ctx context.Context, db listingTaskSchemaQuerier) error {
	var ready bool
	if err := db.QueryRow(ctx, listingTaskSchemaPreflightSQL).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return errors.New("required listing task schema is not ready")
	}
	return nil
}

// CheckListingTaskSchema fails closed unless all tables and columns required by
// the background listing worker are present with their expected PostgreSQL types.
func (s *Service) CheckListingTaskSchema(ctx context.Context) error {
	return checkListingTaskSchema(ctx, s.db)
}

// listingTaskClaim is server-only: never serialize the opaque scan cursor
// or lease token in a desktop response.
type listingTaskClaim struct {
	ID, Owner, Store, ParentSeller, Seller string
	Scope                                  ListingScope
	ScrollID, LeaseToken, NextItem         string
	Failures, IncompleteScanRetries        int
	ScanComplete, Reclaimed, CursorStale   bool
}

type ListingTaskStatus struct {
	ID                   string         `json:"id"`
	RunID                string         `json:"run_id,omitempty"`
	RunTotalScopes       int            `json:"run_total_scopes,omitempty"`
	StoreID              string         `json:"store_id,omitempty"`
	StoreNickname        string         `json:"store_nickname,omitempty"`
	Site                 string         `json:"site_id,omitempty"`
	Logistic             string         `json:"logistic_type,omitempty"`
	State                string         `json:"state"`
	Total                *int           `json:"total"`
	Discovered           int            `json:"discovered"`
	ScanComplete         bool           `json:"scan_complete"`
	Processed            int            `json:"processed"`
	Saved                int            `json:"saved"`
	Partial              int            `json:"partial"`
	Skipped              int            `json:"skipped"`
	SnapshotRejected     int            `json:"snapshot_rejected"`
	NeedsReview          int            `json:"needs_review"`
	ScanRestarts         int            `json:"scan_restarts"`
	CursorExpiryRestarts int            `json:"cursor_expiry_restarts"`
	ErrorCode            string         `json:"error_code,omitempty"`
	UpdatedAt            time.Time      `json:"updated_at"`
	FinishedAt           *time.Time     `json:"finished_at,omitempty"`
	Review               *ListingReview `json:"review,omitempty"`
}

// Recheck the current authorization inside the same transaction that
// advances a checkpoint. Acquire the store lock before the task lock to
// avoid lock-order inversions across worker and review operations.
func lockListingTaskScope(ctx context.Context, tx pgx.Tx, owner, store string, row tokenSnapshot) error {
	var valid bool
	err := tx.QueryRow(ctx, `SELECT COALESCE(status='connected' AND seller_id=$3
		AND access_token_ciphertext=$4 AND marketplaces=$5::jsonb AND marketplaces_status=$6,false)
		FROM app.meli_store_connections
		WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`,
		store, owner, row.sellerID, row.accessCipher, row.marketsJSON, row.marketsStatus).Scan(&valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStoreNotFound
	}
	if err == nil && !valid {
		return ErrListingAuthorizationChanged
	}
	return err
}

// One bounded lease covers one worker step. An expired running claim must
// be treated as an unknown scan outcome: restart the scan if not complete,
// retaining all unique discovered IDs. A persisted cursor whose own checkpoint
// is older than three minutes is unsafe to reuse. updated_at tracks task activity
// and is deliberately independent from the upstream cursor's lifetime.
func (s *Service) claimListingTask(ctx context.Context) (listingTaskClaim, error) {
	var c listingTaskClaim
	err := s.db.QueryRow(ctx, `WITH candidate AS (
		SELECT t.id,t.state='running' AS reclaimed,
			(t.scroll_id<>'' AND NOT t.scan_complete AND
			(t.scroll_id_updated_at IS NULL OR
			 t.scroll_id_updated_at<=clock_timestamp()-interval '3 minutes')) AS cursor_stale
		FROM app.meli_listing_tasks t
		WHERE ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp())
			OR (t.state='running' AND t.lease_until<=clock_timestamp()))
			AND EXISTS (SELECT FROM app.meli_store_connections c WHERE c.id=t.store_id AND c.owner_user_id=t.owner_user_id
                AND c.operations_enabled AND `+listingTaskCurrentBinding+`)
            AND NOT EXISTS (
				SELECT 1 FROM app.meli_listing_tasks active
				WHERE active.id<>t.id AND active.store_id=t.store_id
					AND active.site_id=t.site_id AND active.logistic_type=t.logistic_type AND active.seller_id=t.seller_id
					AND active.state='running' AND active.lease_until>clock_timestamp()
			)
		ORDER BY t.next_due_at,t.id LIMIT 1 FOR UPDATE OF t SKIP LOCKED
	)
	UPDATE app.meli_listing_tasks t SET state='running',lease_token=gen_random_uuid(),
		lease_until=clock_timestamp()+interval '60 seconds',updated_at=clock_timestamp()
	FROM candidate c WHERE t.id=c.id
	RETURNING t.id::text,t.owner_user_id::text,t.store_id::text,t.parent_seller_id,t.seller_id,
		t.site_id,t.logistic_type,t.scroll_id,t.lease_token::text,t.scan_complete,c.reclaimed,t.consecutive_failures,t.incomplete_scan_retries,
		CASE WHEN t.scan_complete THEN COALESCE((SELECT i.listing_id FROM app.meli_listing_task_items i
			WHERE i.task_id=t.id AND i.state='pending' ORDER BY i.listing_id LIMIT 1),'') ELSE '' END,c.cursor_stale`).
		Scan(&c.ID, &c.Owner, &c.Store, &c.ParentSeller, &c.Seller,
			&c.Scope.Site, &c.Scope.Logistic, &c.ScrollID, &c.LeaseToken, &c.ScanComplete, &c.Reclaimed, &c.Failures, &c.IncompleteScanRetries, &c.NextItem, &c.CursorStale)
	return c, err
}

func lockListingTaskLease(ctx context.Context, tx pgx.Tx, c listingTaskClaim) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_listing_tasks
		WHERE id=$1::uuid AND lease_token=$2::uuid AND lease_until>clock_timestamp()
		AND state='running' AND owner_user_id=$3::uuid AND store_id=$4::uuid
		AND parent_seller_id=$5 AND seller_id=$6 AND site_id=$7 AND logistic_type=$8
		FOR UPDATE`, c.ID, c.LeaseToken, c.Owner, c.Store, c.ParentSeller, c.Seller,
		c.Scope.Site, c.Scope.Logistic).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return errListingTaskLease
	}
	return err
}

// An empty scan response is terminal only when it has no continuation cursor,
// a reported total is known, and that total is not ahead of the unique IDs staged.
// Mismatches restart discovery while preserving IDs; repeated mismatches pause
// for review instead of recording a false successful sync.
const maxListingIncompleteScanRetries = 2

func (s *Service) stageListingTaskPage(ctx context.Context, c listingTaskClaim, row tokenSnapshot, page listingScanPage) error {
	_, err := s.stageListingTaskPageResult(ctx, c, row, page)
	return err
}

func (s *Service) stageListingTaskPageResult(ctx context.Context, c listingTaskClaim, row tokenSnapshot, page listingScanPage) (string, error) {
	if c.ScanComplete || c.Reclaimed || row.sellerID != c.ParentSeller {
		return "", errListingTaskLease
	}
	if err := page.validate(c.Seller); err != nil {
		return "", err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, c.Owner, c.Store, row); err != nil {
		return "", err
	}
	if err := lockListingTaskLease(ctx, tx, c); err != nil {
		return "", err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id,state)
        SELECT t.id,u.id,CASE WHEN t.incremental AND l.listing_id IS NOT NULL
          AND l.details->>'partial' IS DISTINCT FROM 'true'
          AND (l.checked_at>now()-interval '5 days' OR ((l.checked_at IS NULL OR l.checked_at>now()-interval '14 days') AND mod(abs(hashtext(u.id)::bigint),7)<>extract(isodow FROM now())::int-1))
          THEN 'saved' ELSE 'pending' END
        FROM app.meli_listing_tasks t CROSS JOIN unnest($2::text[]) AS u(id)
        LEFT JOIN app.meli_published_listings l ON l.store_id=t.store_id AND l.site_id=t.site_id
          AND l.logistic_type=t.logistic_type AND l.listing_id=u.id AND l.details->>'seller_id'=t.seller_id
        WHERE t.id=$1::uuid
		ON CONFLICT (task_id,listing_id) DO NOTHING`, c.ID, page.IDs); err != nil {
		return "", err
	}

	var discovered, storedTotal int
	var hasStoredTotal bool
	if err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid),
		COALESCE(reported_total,0),reported_total IS NOT NULL
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, c.ID).
		Scan(&discovered, &storedTotal, &hasStoredTotal); err != nil {
		return "", err
	}
	knownTotal := page.Paging.Total
	if knownTotal == nil && hasStoredTotal {
		knownTotal = &storedTotal
	}
	var reportedValue any
	if page.Paging.Total != nil {
		reportedValue = *page.Paging.Total
	}

	// Missing total is ambiguous too: without a total from this or an earlier
	// page, an empty response cannot prove that discovery is complete.
	incomplete := len(page.IDs) == 0 &&
		(page.ScrollID != "" || knownTotal == nil || *knownTotal > discovered)
	if incomplete {
		if c.IncompleteScanRetries >= maxListingIncompleteScanRetries {
			review, marshalErr := json.Marshal(&ListingReview{Reason: "listing_scan_incomplete"})
			if marshalErr != nil {
				return "", marshalErr
			}
			tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id='',scroll_id_updated_at=NULL,
				reported_total=COALESCE($3,reported_total),state='needs_review',
				review=$4::jsonb,error_code='listing_scan_incomplete',
				lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
				WHERE id=$1::uuid AND scroll_id=$2 AND state='running'
				AND lease_token=$5::uuid AND NOT scan_complete`,
				c.ID, c.ScrollID, reportedValue, string(review), c.LeaseToken)
			if err != nil {
				return "", err
			}
			if tag.RowsAffected() != 1 {
				return "", errListingTaskLease
			}
			return "needs_review", tx.Commit(ctx)
		}

		tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id='',scroll_id_updated_at=NULL,
			reported_total=COALESCE($3,reported_total),
			incomplete_scan_retries=incomplete_scan_retries+1,scan_restarts=scan_restarts+1,
			state='retry_wait',lease_token=NULL,lease_until=NULL,
			consecutive_failures=consecutive_failures+1,error_code='listing_scan_incomplete',
			next_due_at=clock_timestamp()+interval '30 seconds',updated_at=clock_timestamp()
			WHERE id=$1::uuid AND scroll_id=$2 AND state='running'
			AND lease_token=$4::uuid AND NOT scan_complete`,
			c.ID, c.ScrollID, reportedValue, c.LeaseToken)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() != 1 {
			return "", errListingTaskLease
		}
		return "retry_wait", tx.Commit(ctx)
	}

	done := len(page.IDs) == 0
	scroll := page.ScrollID
	if done {
		scroll = ""
	}
	// Mercado Libre's scan flow reuses one scroll_id across all pages. Keep
	// the first-seen timestamp while that opaque cursor remains unchanged.
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id=$3,
		scroll_id_updated_at=CASE
			WHEN $3='' THEN NULL
			WHEN $3=scroll_id AND scroll_id_updated_at IS NOT NULL THEN scroll_id_updated_at
			ELSE clock_timestamp()
		END,
		scan_complete=$4,reported_total=COALESCE($5,reported_total),
		incomplete_scan_retries=CASE WHEN $4 THEN 0 ELSE incomplete_scan_retries END,
		cursor_expiry_restarts=CASE WHEN $4 THEN 0 ELSE cursor_expiry_restarts END,
		state='queued',lease_token=NULL,lease_until=NULL,
		next_due_at=clock_timestamp(),updated_at=clock_timestamp(),consecutive_failures=0,
		error_code=CASE WHEN NOT $4 AND cursor_expiry_restarts>0 THEN 'listing_scan_restarted' ELSE '' END
		WHERE id=$1::uuid AND scroll_id=$2 AND NOT scan_complete`,
		c.ID, c.ScrollID, scroll, done, page.Paging.Total)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errListingTaskLease
	}
	return "scan_checkpoint", tx.Commit(ctx)
}

// A lost lease/ambiguous cursor cannot safely continue with the same scroll
// token. Reset only scan discovery; unique IDs and completed detail results
// remain available for deduplication.
func (s *Service) resetListingTaskScan(ctx context.Context, c listingTaskClaim, row tokenSnapshot) (string, error) {
	if c.ScanComplete || row.sellerID != c.ParentSeller {
		return "", errListingTaskLease
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, c.Owner, c.Store, row); err != nil {
		return "", err
	}
	if err := lockListingTaskLease(ctx, tx, c); err != nil {
		return "", err
	}
	var state string
	err = tx.QueryRow(ctx, `UPDATE app.meli_listing_tasks SET scroll_id='',scroll_id_updated_at=NULL,
		reported_total=NULL,scan_restarts=scan_restarts+1,
		cursor_expiry_restarts=cursor_expiry_restarts+CASE WHEN $2 THEN 1 ELSE 0 END,
		state=CASE WHEN $2 AND cursor_expiry_restarts+1 >= $3 THEN 'needs_review' ELSE 'queued' END,
		review=CASE WHEN $2 AND cursor_expiry_restarts+1 >= $3 THEN jsonb_build_object('reason','listing_scan_restart_limit') ELSE review END,
		error_code=CASE WHEN $2 AND cursor_expiry_restarts+1 >= $3 THEN 'listing_scan_restart_limit'
			WHEN $2 THEN 'listing_scan_restarted' ELSE error_code END,
		lease_token=NULL,lease_until=NULL,next_due_at=clock_timestamp(),updated_at=clock_timestamp()
		WHERE id=$1::uuid AND NOT scan_complete RETURNING state`, c.ID, c.CursorStale, maxListingCursorExpiryRestarts).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errListingTaskLease
	}
	if err != nil {
		return "", err
	}
	return state, tx.Commit(ctx)
}

// The status contract exposes only counts derived from persisted unique IDs.
// Until discovery completes, the upstream reported total is informational;
// it may be absent or change as the seller's catalog changes.
func (s *Service) getListingTaskStatus(ctx context.Context, owner, store string, scope ListingScope) (ListingTaskStatus, error) {
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return ListingTaskStatus{}, err
	}
	var status ListingTaskStatus
	err = s.db.QueryRow(ctx, `SELECT t.id::text,t.state,
		CASE WHEN t.scan_complete THEN counts.discovered ELSE t.reported_total END,
		counts.discovered,t.scan_complete,counts.processed,counts.saved,counts.partial,counts.skipped,counts.snapshot_rejected,
		CASE WHEN t.state='needs_review' THEN 1 ELSE 0 END,t.scan_restarts,t.cursor_expiry_restarts,t.error_code,t.updated_at,t.finished_at,t.review
		FROM app.meli_listing_tasks t
		JOIN app.meli_store_connections c ON c.id=t.store_id AND c.owner_user_id=t.owner_user_id
		CROSS JOIN LATERAL (
			SELECT count(*) AS discovered,count(*) FILTER (WHERE state<>'pending') AS processed,
				count(*) FILTER (WHERE state='saved') AS saved,
				count(*) FILTER (WHERE state='partial') AS partial,count(*) FILTER (WHERE state='skipped') AS skipped,
    count(*) FILTER (WHERE state='skipped' AND error_code='snapshot_rejected') AS snapshot_rejected
			FROM app.meli_listing_task_items WHERE task_id=t.id
		) counts
		WHERE t.owner_user_id=$1::uuid AND t.store_id=$2::uuid AND t.site_id=$3 AND t.logistic_type=$4
		AND t.seller_id=$5 AND t.parent_seller_id=$6 AND c.seller_id=$6 AND c.status='connected'
		AND c.marketplaces=$7::jsonb AND c.marketplaces_status=$8`,
		owner, store, scope.Site, scope.Logistic, seller, row.sellerID, row.marketsJSON, row.marketsStatus).
		Scan(&status.ID, &status.State, &status.Total, &status.Discovered, &status.ScanComplete, &status.Processed, &status.Saved,
			&status.Partial, &status.Skipped, &status.SnapshotRejected, &status.NeedsReview, &status.ScanRestarts, &status.CursorExpiryRestarts, &status.ErrorCode, &status.UpdatedAt, &status.FinishedAt, &status.Review)
	if errors.Is(err, pgx.ErrNoRows) {
		return ListingTaskStatus{}, ErrListingTaskNotFound
	}
	return status, err
}

// If a scan request may have reached the platform but its response was lost,
// do not reuse a possibly-consumed scroll cursor. Restart discovery after the
// normal backoff; staged IDs and completed detail rows remain intact.
// Use the largest representable duration so a valid Retry-After is not
// shortened by an arbitrary operational cap.
const maxListingRetryDelay = time.Duration(1<<63 - 1)

func (s *Service) retryListingTaskScan(ctx context.Context, c listingTaskClaim, row tokenSnapshot, delay time.Duration, code string, cursorMayExpire bool) (string, error) {
	if c.ScanComplete || row.sellerID != c.ParentSeller {
		return "", errListingTaskLease
	}
	if delay < time.Second {
		delay = time.Second
	}
	if delay > maxListingRetryDelay {
		delay = maxListingRetryDelay
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, c.Owner, c.Store, row); err != nil {
		return "", err
	}
	if err := lockListingTaskLease(ctx, tx, c); err != nil {
		return "", err
	}
	var state string
	err = tx.QueryRow(ctx, `UPDATE app.meli_listing_tasks SET
		state=CASE WHEN $5 AND cursor_expiry_restarts+1 >= $6 THEN 'needs_review' ELSE 'retry_wait' END,
		scroll_id='',scroll_id_updated_at=NULL,
		reported_total=NULL,scan_restarts=scan_restarts+1,
		cursor_expiry_restarts=cursor_expiry_restarts+CASE WHEN $5 THEN 1 ELSE 0 END,
		review=CASE WHEN $5 AND cursor_expiry_restarts+1 >= $6 THEN jsonb_build_object('reason','listing_scan_restart_limit') ELSE review END,
		consecutive_failures=consecutive_failures+1,
		error_code=CASE WHEN $5 AND cursor_expiry_restarts+1 >= $6 THEN 'listing_scan_restart_limit' ELSE $3 END,
		next_due_at=clock_timestamp()+($4::double precision * interval '1 millisecond'),
		lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
		WHERE id=$1::uuid AND state='running' AND lease_token=$2::uuid AND NOT scan_complete RETURNING state`,
		c.ID, c.LeaseToken, code, delay.Milliseconds(), cursorMayExpire, maxListingCursorExpiryRestarts).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errListingTaskLease
	}
	if err != nil {
		return "", err
	}
	return state, tx.Commit(ctx)
}

// Defer a request that never reached the provider, without spending a failure
// attempt. Keep its cursor and original age: the next claim checks staleness
// after the cooldown and charges the same expiry restart budget if necessary.
func (s *Service) deferListingTask(ctx context.Context, c listingTaskClaim, row tokenSnapshot, delay time.Duration) error {
	if delay < time.Second {
		delay = time.Second
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, c.Owner, c.Store, row); err != nil {
		return err
	}
	if err := lockListingTaskLease(ctx, tx, c); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='retry_wait',
		error_code='listing_worker_deferred',
		next_due_at=clock_timestamp()+($3::double precision * interval '1 millisecond'),
		lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
		WHERE id=$1::uuid AND state='running' AND lease_token=$2::uuid`,
		c.ID, c.LeaseToken, delay.Milliseconds())
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	return tx.Commit(ctx)
}

func (s *Service) retryListingTask(ctx context.Context, c listingTaskClaim, delay time.Duration, code string) error {
	if delay < time.Second {
		delay = time.Second
	}
	if delay > maxListingRetryDelay {
		delay = maxListingRetryDelay
	}
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='retry_wait',
		consecutive_failures=consecutive_failures+1,error_code=$3,
		next_due_at=clock_timestamp()+($4::double precision * interval '1 millisecond'),lease_token=NULL,lease_until=NULL,
		updated_at=clock_timestamp()
		WHERE id=$1::uuid AND state='running' AND lease_token=$2::uuid AND lease_until>clock_timestamp()`,
		c.ID, c.LeaseToken, code, delay.Milliseconds())
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	return nil
}

func (s *Service) failListingTask(ctx context.Context, c listingTaskClaim, code string) error {
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='failed',error_code=$3,
		finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
		WHERE id=$1::uuid AND state='running' AND lease_token=$2::uuid AND lease_until>clock_timestamp()`, c.ID, c.LeaseToken, code)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	return nil
}

func (s *Service) reviewListingTask(ctx context.Context, c listingTaskClaim, row tokenSnapshot, review *ListingReview, code string) error {
	var raw any
	if review != nil {
		encoded, err := json.Marshal(review)
		if err != nil {
			return err
		}
		raw = string(encoded)
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, c.Owner, c.Store, row); err != nil {
		return err
	}
	if err := lockListingTaskLease(ctx, tx, c); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='needs_review',review=$3::jsonb,
		error_code=$4,lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp()
		WHERE id=$1::uuid AND state='running' AND lease_token=$2::uuid`, c.ID, c.LeaseToken, raw, code)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	return tx.Commit(ctx)
}

// All detail writers hold the store lock. A late response must not roll
// a newer platform snapshot back, including when a partial body lacks a date.
func saveListingDetail(ctx context.Context, tx pgx.Tx, store string, scope ListingScope, detail *listingDetail) error {
	id := detail.ID
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	if detail.Partial {
		var previous json.RawMessage
		readErr := tx.QueryRow(ctx, `SELECT details FROM app.meli_published_listings
				WHERE (store_id,site_id,logistic_type,listing_id)=($1::uuid,$2,$3,$4)
				AND seller_id=$5`, store, scope.Site, scope.Logistic, id, detail.Seller.String()).Scan(&previous)
		if readErr != nil && !errors.Is(readErr, pgx.ErrNoRows) {
			return readErr
		}
		if readErr == nil {
			raw, err = mergePartialListing(previous, raw)
			if err != nil {
				return err
			}
		}
	}
	tag, err := tx.Exec(ctx, `INSERT INTO app.meli_published_listings AS existing
			(store_id,site_id,logistic_type,listing_id,details,checked_at) VALUES ($1::uuid,$2,$3,$4,$5,clock_timestamp())
			ON CONFLICT (store_id,site_id,logistic_type,seller_id,listing_id)
			DO UPDATE SET details=CASE
				WHEN EXCLUDED.details->'tags' = 'null'::jsonb
				  AND existing.details ? 'tags'
				THEN jsonb_set(EXCLUDED.details,'{tags}',existing.details->'tags')
				ELSE EXCLUDED.details END,detail_unavailable_at=NULL,checked_at=EXCLUDED.checked_at
 WHERE NOT COALESCE(pg_input_is_valid(existing.details->>'last_updated','timestamptz'),false)
 OR CASE WHEN pg_input_is_valid(existing.details->>'last_updated','timestamptz') AND pg_input_is_valid($6::text,'timestamptz')
 THEN $6::text::timestamptz >= (existing.details->>'last_updated')::timestamptz ELSE false END`,
		store, scope.Site, scope.Logistic, id, raw, detail.LastUpdated)
	if err != nil {
		return err
	}
	// Both the snapshot clock and the reassignment trigger can reject a write.
	// Successful SQL alone is not a receipt for these details.
	if tag.RowsAffected() != 1 {
		return errListingSnapshotNotApplied
	}
	return nil
}

func (s *Service) saveListingTaskItem(ctx context.Context, c listingTaskClaim, row tokenSnapshot, id string, detail *listingDetail, unavailableAt *time.Time) error {
	_, err := s.saveListingTaskItemResult(ctx, c, row, id, detail, unavailableAt)
	return err
}

func (s *Service) saveListingTaskItemResult(ctx context.Context, c listingTaskClaim, row tokenSnapshot, id string, detail *listingDetail, unavailableAt *time.Time) (string, error) {
	if (detail == nil) == (unavailableAt == nil) {
		return "", ErrListingResponse
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, c.Owner, c.Store, row); err != nil {
		return "", err
	}
	if err := lockListingTaskLease(ctx, tx, c); err != nil {
		return "", err
	}
	nextState, code := "skipped", ""
	if unavailableAt != nil {
		_, err = tx.Exec(ctx, `UPDATE app.meli_published_listings SET detail_unavailable_at=$6
			WHERE (store_id,site_id,logistic_type,listing_id)=($1::uuid,$2,$3,$4)
			AND seller_id=$5`, c.Store, c.Scope.Site, c.Scope.Logistic, id, c.Seller, unavailableAt)
		if err != nil {
			return "", err
		}
	} else {
		switch err = saveListingDetail(ctx, tx, c.Store, c.Scope, detail); {
		case errors.Is(err, errListingSnapshotNotApplied):
			code = "snapshot_rejected"
		case err != nil:
			return "", err
		case detail.Partial:
			nextState = "partial"
		default:
			nextState = "saved"
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_task_items SET state=$3,error_code=$4
		WHERE task_id=$1::uuid AND listing_id=$2 AND state='pending'`, c.ID, id, nextState, code)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errListingTaskLease
	}
	tag, err = tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='queued',lease_token=NULL,
		lease_until=NULL,next_due_at=clock_timestamp(),consecutive_failures=0,error_code='',
		updated_at=clock_timestamp() WHERE id=$1::uuid AND lease_token=$2::uuid`, c.ID, c.LeaseToken)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errListingTaskLease
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	if code != "" {
		return code, nil
	}
	return nextState, nil
}

func (s *Service) completeListingTask(ctx context.Context, c listingTaskClaim, row tokenSnapshot) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, c.Owner, c.Store, row); err != nil {
		return err
	}
	if err := lockListingTaskLease(ctx, tx, c); err != nil {
		return err
	}
	var pending int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_task_items
		WHERE task_id=$1::uuid AND state='pending'`, c.ID).Scan(&pending); err != nil {
		return err
	}
	if pending != 0 {
		return errListingTaskLease
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='completed',scan_complete=true,
		finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL,error_code='',
		updated_at=clock_timestamp() WHERE id=$1::uuid AND lease_token=$2::uuid AND scan_complete`,
		c.ID, c.LeaseToken)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	_, err = tx.Exec(ctx, `INSERT INTO app.meli_listing_syncs
		(store_id,site_id,logistic_type,seller_id,synced_at)
		VALUES ($1::uuid,$2,$3,$4,clock_timestamp())
		ON CONFLICT (store_id,site_id,logistic_type,seller_id) DO UPDATE SET
		synced_at=EXCLUDED.synced_at`,
		c.Store, c.Scope.Site, c.Scope.Logistic, c.Seller)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) skipListingTaskItem(ctx context.Context, owner, store string, scope ListingScope, id string) error {
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, owner, store, row); err != nil {
		return err
	}
	if err := checkLockedStoreOperations(ctx, tx, owner, store); err != nil {
		return err
	}
	var taskID, state string
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT id::text,state,review FROM app.meli_listing_tasks
		WHERE owner_user_id=$1::uuid AND store_id=$2::uuid AND site_id=$3 AND logistic_type=$4
		AND seller_id=$5 AND parent_seller_id=$6 FOR UPDATE`,
		owner, store, scope.Site, scope.Logistic, seller, row.sellerID).Scan(&taskID, &state, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrListingTaskNotFound
	}
	if err != nil {
		return err
	}
	if state != "needs_review" {
		return ErrListingReviewChanged
	}
	var review ListingReview
	if err := json.Unmarshal(raw, &review); err != nil || !review.Skippable || review.ListingID != id {
		return ErrListingReviewChanged
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_task_items SET state='skipped'
		WHERE task_id=$1::uuid AND listing_id=$2 AND state='pending'`, taskID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrListingReviewChanged
	}
	reviewRaw, err := json.Marshal(review)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO app.meli_listing_syncs AS state
		(store_id,site_id,logistic_type,seller_id,last_skipped_review)
		VALUES ($1::uuid,$2,$3,$4,$5::jsonb || jsonb_build_object('confirmed_at',clock_timestamp()))
		ON CONFLICT (store_id,site_id,logistic_type,seller_id) DO UPDATE SET
		last_skipped_review=EXCLUDED.last_skipped_review`,
		store, scope.Site, scope.Logistic, seller, string(reviewRaw))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='queued',review=NULL,error_code='',
		next_due_at=clock_timestamp(),updated_at=clock_timestamp()
		WHERE id=$1::uuid AND state='needs_review'`, taskID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) ListingTasksEnabled() bool { return s.cfg.ListingTasksEnabled }

func (s *Service) retryListingTaskReview(ctx context.Context, owner, store string, scope ListingScope, id string) error {
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, owner, store, row); err != nil {
		return err
	}
	if err := checkLockedStoreOperations(ctx, tx, owner, store); err != nil {
		return err
	}
	var taskID, state string
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT id::text,state,review FROM app.meli_listing_tasks
		WHERE owner_user_id=$1::uuid AND store_id=$2::uuid AND site_id=$3 AND logistic_type=$4
		AND seller_id=$5 AND parent_seller_id=$6 FOR UPDATE`,
		owner, store, scope.Site, scope.Logistic, seller, row.sellerID).Scan(&taskID, &state, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrListingTaskNotFound
	}
	if err != nil {
		return err
	}
	if state != "needs_review" {
		return ErrListingReviewChanged
	}
	var review ListingReview
	if err := json.Unmarshal(raw, &review); err != nil || review.ListingID != id {
		return ErrListingReviewChanged
	}
	var itemState string
	if err := tx.QueryRow(ctx, `SELECT state FROM app.meli_listing_task_items
		WHERE task_id=$1::uuid AND listing_id=$2 FOR UPDATE`, taskID, id).Scan(&itemState); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrListingReviewChanged
		}
		return err
	}
	if itemState != "pending" {
		return ErrListingReviewChanged
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='queued',review=NULL,error_code='',
		next_due_at=clock_timestamp(),updated_at=clock_timestamp()
		WHERE id=$1::uuid AND state='needs_review'`, taskID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrListingReviewChanged
	}
	return tx.Commit(ctx)
}

func (s *Service) GetListingTaskStatus(ctx context.Context, owner, store string, scope ListingScope) (ListingTaskStatus, error) {
	return s.getListingTaskStatus(ctx, owner, store, scope)
}

func (s *Service) SkipListingTaskItem(ctx context.Context, owner, store string, scope ListingScope, id string) error {
	if !listingID.MatchString(id) {
		return ErrListingReviewChanged
	}
	return s.skipListingTaskItem(ctx, owner, store, scope, id)
}

func (s *Service) RetryListingTaskReview(ctx context.Context, owner, store string, scope ListingScope, id string) error {
	if !s.ListingTasksEnabled() {
		return errors.New("background listing sync is disabled")
	}
	if !listingID.MatchString(id) {
		return ErrListingReviewChanged
	}
	return s.retryListingTaskReview(ctx, owner, store, scope, id)
}

func (s *Service) restartListingTask(ctx context.Context, owner, store string, scope ListingScope) (string, error) {
	row, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, owner, store, row); err != nil {
		return "", err
	}
	if err := checkLockedStoreOperations(ctx, tx, owner, store); err != nil {
		return "", err
	}
	var id, state, taskOwner, parent, taskSeller, reviewReason string
	err = tx.QueryRow(ctx, `SELECT id::text,state,owner_user_id::text,parent_seller_id,seller_id,
		COALESCE(review->>'reason','')
		FROM app.meli_listing_tasks WHERE (store_id,site_id,logistic_type,seller_id)=($1::uuid,$2,$3,$4)
		FOR UPDATE`, store, scope.Site, scope.Logistic, seller).Scan(&id, &state, &taskOwner, &parent, &taskSeller, &reviewReason)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrListingTaskNotFound
	}
	if err != nil {
		return "", err
	}
	if taskOwner != owner || parent != row.sellerID || taskSeller != seller {
		return "", ErrListingAuthorizationChanged
	}
	// Repeated clicks from another window after a restart should observe the
	// same queued/running task, not fail or create another task.
	if state == "queued" || state == "running" || state == "retry_wait" {
		return id, tx.Commit(ctx)
	}
	if (state != "failed" && state != "needs_review") ||
		(state == "needs_review" && reviewReason != "" && reviewReason != "listing_scan_incomplete" && reviewReason != "listing_scan_restart_limit") {
		return "", ErrListingReviewChanged
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET state='queued',scroll_id='',scroll_id_updated_at=NULL,
		scan_complete=false,reported_total=NULL,scan_restarts=scan_restarts+1,
		incomplete_scan_retries=0,cursor_expiry_restarts=0,review=NULL,error_code='',
		finished_at=NULL,lease_token=NULL,lease_until=NULL,
		next_due_at=CASE WHEN error_code='listing_scan_restart_limit' THEN GREATEST(next_due_at,clock_timestamp()) ELSE clock_timestamp() END,
		updated_at=clock_timestamp() WHERE id=$1::uuid`, id)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", ErrListingTaskNotFound
	}
	return id, tx.Commit(ctx)
}

func (s *Service) RestartListingTask(ctx context.Context, owner, store string, scope ListingScope) (string, error) {
	if !s.ListingTasksEnabled() {
		return "", errors.New("background listing sync is disabled")
	}
	return s.restartListingTask(ctx, owner, store, scope)
}

func (s *Service) ListListingTaskStatuses(ctx context.Context, owner string) ([]ListingTaskStatus, error) {
	rows, err := s.db.Query(ctx, `SELECT COALESCE(rt.run_id::text,''),COALESCE(r.total_scopes,0),t.id::text,t.state,
		CASE WHEN t.scan_complete THEN counts.discovered ELSE t.reported_total END,
		counts.discovered,t.scan_complete,counts.processed,counts.saved,counts.partial,counts.skipped,counts.snapshot_rejected,
		CASE WHEN t.state='needs_review' THEN 1 ELSE 0 END,
		t.scan_restarts,t.cursor_expiry_restarts,t.error_code,t.updated_at,t.finished_at,t.review,t.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),t.site_id,t.logistic_type
		FROM app.meli_listing_tasks t
		LEFT JOIN app.meli_listing_sync_run_tasks rt ON rt.task_id=t.id
		LEFT JOIN app.meli_listing_sync_runs r ON r.id=rt.run_id AND r.owner_user_id=t.owner_user_id
		JOIN app.meli_store_connections c ON c.id=t.store_id AND c.owner_user_id=t.owner_user_id
		CROSS JOIN LATERAL (
			SELECT count(*) AS discovered,count(*) FILTER (WHERE state<>'pending') AS processed,
				count(*) FILTER (WHERE state='saved') AS saved,
				count(*) FILTER (WHERE state='partial') AS partial,count(*) FILTER (WHERE state='skipped') AS skipped,
    count(*) FILTER (WHERE state='skipped' AND error_code='snapshot_rejected') AS snapshot_rejected
			FROM app.meli_listing_task_items WHERE task_id=t.id
		) counts
		WHERE t.owner_user_id=$1::uuid AND `+listingTaskCurrentBinding+` AND (
			t.state IN ('queued','running','retry_wait','needs_review')
			OR t.finished_at>clock_timestamp()-interval '10 minutes'
			OR EXISTS (
				SELECT 1 FROM app.meli_listing_sync_run_tasks sibling_link
				JOIN app.meli_listing_tasks sibling ON sibling.id=sibling_link.task_id
				WHERE sibling_link.run_id=rt.run_id
					AND (sibling.state IN ('queued','running','retry_wait','needs_review')
						OR sibling.finished_at>clock_timestamp()-interval '10 minutes')
			)
		)
		ORDER BY CASE WHEN t.state='needs_review' THEN 0
			WHEN t.state IN ('queued','running','retry_wait') THEN 1 ELSE 2 END,t.updated_at DESC
		LIMIT 500`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ListingTaskStatus, 0)
	for rows.Next() {
		var item ListingTaskStatus
		if err := rows.Scan(&item.RunID, &item.RunTotalScopes, &item.ID, &item.State, &item.Total, &item.Discovered, &item.ScanComplete,
			&item.Processed, &item.Saved, &item.Partial, &item.Skipped, &item.SnapshotRejected, &item.NeedsReview, &item.ScanRestarts, &item.CursorExpiryRestarts, &item.ErrorCode,
			&item.UpdatedAt, &item.FinishedAt, &item.Review, &item.StoreID, &item.StoreNickname,
			&item.Site, &item.Logistic); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
