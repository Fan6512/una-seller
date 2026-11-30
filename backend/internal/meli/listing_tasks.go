package meli

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var errListingTaskLease = errors.New("listing task lease changed")

// listingTaskClaim is server-only: never serialize the opaque scan cursor
// or lease token in a desktop response.
type listingTaskClaim struct {
	ID, Owner, Store, ParentSeller, Seller string
	Scope                                 ListingScope
	ScrollID, LeaseToken                  string
	ScanComplete, Reclaimed               bool
}

type ListingTaskStatus struct {
	ID        string     `json:"id"`
	State     string     `json:"state"`
	Total     *int       `json:"total"`
	Processed int       `json:"processed"`
	Saved     int        `json:"saved"`
	Partial   int        `json:"partial"`
	Skipped   int        `json:"skipped"`
	ErrorCode string     `json:"error_code,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Start is idempotent for an active task. A terminal task is replaced only
// on an explicit new start; prior published listing snapshots are untouched.
func (s *Service) startListingTask(ctx context.Context, owner, store string, scope ListingScope) (string, error) {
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
	var id, state, taskOwner, parent, taskSeller string
	err = tx.QueryRow(ctx, `SELECT id::text,state,owner_user_id::text,parent_seller_id,seller_id
		FROM app.meli_listing_tasks WHERE (store_id,site_id,logistic_type)=($1::uuid,$2,$3)
		FOR UPDATE`, store, scope.Site, scope.Logistic).Scan(&id, &state, &taskOwner, &parent, &taskSeller)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if err == nil {
		if taskOwner == owner && parent == row.sellerID && taskSeller == seller &&
			state != "completed" && state != "failed" {
			return id, tx.Commit(ctx)
		}
		if _, err = tx.Exec(ctx, `DELETE FROM app.meli_listing_tasks WHERE id=$1::uuid`, id); err != nil {
			return "", err
		}
	}
	err = tx.QueryRow(ctx, `INSERT INTO app.meli_listing_tasks
		(store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id)
		VALUES ($1::uuid,$2::uuid,$3,$4,$5,$6) RETURNING id::text`,
		store, owner, row.sellerID, scope.Site, scope.Logistic, seller).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

// Recheck the current authorization inside the same transaction that
// advances a checkpoint. The store lock is always acquired before a task
// lock, including start, to avoid lock-order inversions.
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
// retaining all unique discovered IDs.
func (s *Service) claimListingTask(ctx context.Context) (listingTaskClaim, error) {
	var c listingTaskClaim
	err := s.db.QueryRow(ctx, `WITH candidate AS (
		SELECT id,state='running' AS reclaimed FROM app.meli_listing_tasks
		WHERE (state IN ('queued','retry_wait') AND next_due_at<=clock_timestamp())
			OR (state='running' AND lease_until<=clock_timestamp())
		ORDER BY next_due_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
	)
	UPDATE app.meli_listing_tasks t SET state='running',lease_token=gen_random_uuid(),
		lease_until=clock_timestamp()+interval '60 seconds',updated_at=clock_timestamp()
	FROM candidate c WHERE t.id=c.id
	RETURNING t.id::text,t.owner_user_id::text,t.store_id::text,t.parent_seller_id,t.seller_id,
		t.site_id,t.logistic_type,t.scroll_id,t.lease_token::text,t.scan_complete,c.reclaimed`).
		Scan(&c.ID, &c.Owner, &c.Store, &c.ParentSeller, &c.Seller,
			&c.Scope.Site, &c.Scope.Logistic, &c.ScrollID, &c.LeaseToken, &c.ScanComplete, &c.Reclaimed)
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

// Persist IDs and the next opaque cursor atomically. Never advance the
// cursor on a failed or ambiguous response. Scan discovery is intentionally
// separate from detail processing so a slow detail GET does not expire
// a live scan. An empty page may finish discovery only after the worker
// has verified the real platform terminal-page contract.
func (s *Service) stageListingTaskPage(ctx context.Context, c listingTaskClaim, row tokenSnapshot, page listingScanPage) error {
	if c.ScanComplete || c.Reclaimed || row.sellerID != c.ParentSeller {
		return errListingTaskLease
	}
	if err := page.validate(c.Seller); err != nil {
		return err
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
	if _, err = tx.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id)
		SELECT $1::uuid,id FROM unnest($2::text[]) AS ids(id)
		ON CONFLICT (task_id,listing_id) DO NOTHING`, c.ID, page.IDs); err != nil {
		return err
	}
	done := len(page.IDs) == 0
	scroll := page.ScrollID
	if done {
		scroll = ""
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id=$3,scan_complete=$4,
		reported_total=COALESCE($5,reported_total),state='queued',lease_token=NULL,lease_until=NULL,
		next_due_at=clock_timestamp(),updated_at=clock_timestamp(),consecutive_failures=0,error_code=''
		WHERE id=$1::uuid AND scroll_id=$2 AND NOT scan_complete`,
		c.ID, c.ScrollID, scroll, done, page.Paging.Total)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	return tx.Commit(ctx)
}

// A lost lease/ambiguous cursor cannot safely continue with the same scroll
// token. Reset only scan discovery; unique IDs and completed detail results
// remain available for deduplication.
func (s *Service) resetListingTaskScan(ctx context.Context, c listingTaskClaim, row tokenSnapshot) error {
	if c.ScanComplete || row.sellerID != c.ParentSeller {
		return errListingTaskLease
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
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id='',reported_total=NULL,
		state='queued',lease_token=NULL,lease_until=NULL,next_due_at=clock_timestamp(),updated_at=clock_timestamp()
		WHERE id=$1::uuid AND NOT scan_complete`, c.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errListingTaskLease
	}
	return tx.Commit(ctx)
}
