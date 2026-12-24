package media

import (
	"bytes"
	"context"
	"errors"
	"log"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/dbdiagnostic"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const copyImageMaxAttempts = 3

type copyImageDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

type copyImageClaim struct {
	owner, product, variant, source, lease string
	position, attempts                     int
	closed                                 bool
}

type CopyImageWorker struct {
	db       copyImageDB
	assets   *AssetService
	download func(context.Context, string) ([]byte, error)
}

func NewCopyImageWorker(db *pgxpool.Pool, assets *AssetService) (*CopyImageWorker, error) {
	if db == nil || assets == nil {
		return nil, ErrInvalidStorageConfig
	}
	client := newCopyImageClient()
	return &CopyImageWorker{db: db, assets: assets, download: func(ctx context.Context, raw string) ([]byte, error) {
		return downloadCopyImage(ctx, client, raw)
	}}, nil
}

var ErrCopyImageSchemaUnavailable = errors.New("copy image worker requires migration 0040")

func (w *CopyImageWorker) CheckSchema(ctx context.Context) error {
	var ready bool
	err := w.db.QueryRow(ctx, `SELECT to_regclass('app.meli_copy_tasks') IS NOT NULL
 AND to_regclass('app.media_assets') IS NOT NULL
 AND (SELECT count(*) FROM information_schema.columns WHERE table_schema='app' AND table_name='media_refs'
 AND column_name IN ('copy_attempts','copy_next_due_at','copy_lease_token','copy_lease_until','copy_error_code'))=5`).Scan(&ready)
	if err != nil {
		return dbdiagnostic.Redact(err)
	}
	if !ready {
		return ErrCopyImageSchemaUnavailable
	}
	return nil
}

// Only current refs of completed copy tasks are eligible. Slot edits clear
// the lease or remove the row; unrelated product revisions are irrelevant.
func (w *CopyImageWorker) claim(ctx context.Context) (copyImageClaim, error) {
	var c copyImageClaim
	var state string
	err := w.db.QueryRow(ctx, `WITH candidate AS (
 SELECT r.owner_user_id,r.own_product_id,r.variant_key,r.position,
 CASE WHEN r.copy_attempts >= $1 THEN 'retry_exhausted' ELSE '' END AS terminal
 FROM app.media_refs r
 JOIN app.meli_copy_tasks t ON t.owner_user_id=r.owner_user_id AND t.product_id=r.own_product_id
 AND t.state='completed'
 JOIN app.meli_store_connections sc ON sc.id=t.store_id AND sc.owner_user_id=t.owner_user_id
 WHERE sc.operations_enabled AND NOT EXISTS (
 SELECT 1 FROM app.meli_copy_tasks ct LEFT JOIN app.meli_store_connections cs ON cs.id=ct.store_id AND cs.owner_user_id=ct.owner_user_id
 WHERE ct.owner_user_id=r.owner_user_id AND ct.product_id=r.own_product_id AND ct.state='completed'
 AND NOT COALESCE(cs.operations_enabled,false))
 AND r.state='pending' AND r.copy_next_due_at<=clock_timestamp()
 AND (r.copy_lease_until IS NULL OR r.copy_lease_until<=clock_timestamp())
 ORDER BY r.copy_next_due_at,r.created_at,r.own_product_id,r.variant_key,r.position
 LIMIT 1 FOR UPDATE OF r SKIP LOCKED)
 UPDATE app.media_refs r SET
 state=CASE WHEN c.terminal='' THEN 'pending' ELSE 'failed' END,
 copy_attempts=r.copy_attempts+CASE WHEN c.terminal='' THEN 1 ELSE 0 END,
 copy_lease_token=CASE WHEN c.terminal='' THEN gen_random_uuid() ELSE NULL END,
 copy_lease_until=CASE WHEN c.terminal='' THEN clock_timestamp()+interval '120 seconds' ELSE NULL END,
 copy_error_code=c.terminal
 FROM candidate c WHERE (r.owner_user_id,r.own_product_id,r.variant_key,r.position)=
 (c.owner_user_id,c.own_product_id,c.variant_key,c.position)
 RETURNING r.owner_user_id::text,r.own_product_id::text,r.variant_key,r.position,r.source_url,
 COALESCE(r.copy_lease_token::text,''),r.copy_attempts,r.state`, copyImageMaxAttempts).Scan(
		&c.owner, &c.product, &c.variant, &c.position, &c.source, &c.lease, &c.attempts, &state)
	c.closed = state == "failed"
	return c, err
}

// A fresh owner/product/source permit is checked immediately before download.
// Once this read admits work, completion of that attempt is in-flight and the
// ordinary immutable asset/lease receipt can settle even if the store pauses.
func (w *CopyImageWorker) downloadPermitted(ctx context.Context, c copyImageClaim) (bool, error) {
	var ok bool
	err := w.db.QueryRow(ctx, `SELECT COALESCE(bool_and(COALESCE(sc.operations_enabled,false)),false)
 FROM app.meli_copy_tasks t LEFT JOIN app.meli_store_connections sc ON sc.id=t.store_id AND sc.owner_user_id=t.owner_user_id
 WHERE t.owner_user_id=$1::uuid AND t.product_id=$2::uuid AND t.state='completed'
 AND EXISTS (SELECT 1 FROM app.media_refs r WHERE r.owner_user_id=$1::uuid AND r.own_product_id=$2::uuid
 AND r.variant_key=$3 AND r.position=$4 AND r.source_url=$5 AND r.copy_lease_token=$6::uuid
 AND r.state='pending' AND r.copy_lease_until>clock_timestamp())`, c.owner, c.product, c.variant, c.position, c.source, c.lease).Scan(&ok)
	return ok, err
}
func (w *CopyImageWorker) releaseBeforeDownload(ctx context.Context, c copyImageClaim) error {
	tag, err := w.db.Exec(ctx, `UPDATE app.media_refs SET copy_lease_token=NULL,copy_lease_until=NULL,
 copy_attempts=copy_attempts-1,copy_next_due_at=clock_timestamp(),copy_error_code='store_paused'
 WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND variant_key=$3 AND position=$4
 AND source_url=$5 AND copy_lease_token=$6::uuid AND state='pending' AND copy_attempts=$7 AND copy_attempts>0`,
		c.owner, c.product, c.variant, c.position, c.source, c.lease, c.attempts)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("copy image lease lost")
	}
	return nil
}

// Lock the product and then fence the exact pending slot by owner, URL and
// lease. No remote request occurs in this statement. An independently saved
// immutable asset can remain unreferenced after a lost race; never delete it.
func (w *CopyImageWorker) finish(ctx context.Context, c copyImageClaim, asset *string, code string, retry bool) error {
	tag, err := w.db.Exec(ctx, `WITH product AS (
 SELECT id FROM app.own_products WHERE id=$2::uuid AND owner_user_id=$1::uuid FOR UPDATE)
 UPDATE app.media_refs r SET
 state=CASE WHEN $6::uuid IS NOT NULL THEN 'ready'
            WHEN $8::boolean AND r.copy_attempts<$9 THEN 'pending' ELSE 'failed' END,
 asset_id=$6::uuid,
 copy_error_code=CASE WHEN $6::uuid IS NOT NULL THEN ''
                      WHEN $8::boolean AND r.copy_attempts>=$9 THEN 'retry_exhausted' ELSE $7 END,
 copy_next_due_at=clock_timestamp()+interval '60 seconds',
 copy_lease_token=NULL,copy_lease_until=NULL
 FROM product p WHERE r.owner_user_id=$1::uuid AND r.own_product_id=p.id
 AND r.variant_key=$3 AND r.position=$4 AND r.copy_lease_token=$5::uuid
 AND r.copy_lease_until>clock_timestamp() AND r.state='pending' AND r.source_url=$10`,
		c.owner, c.product, c.variant, c.position, c.lease, asset, code, retry, copyImageMaxAttempts, c.source)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("copy image lease lost")
	}
	return nil
}

func (w *CopyImageWorker) step(parent context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 75*time.Second)
	defer cancel()
	c, err := w.claim(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || c.closed {
		return err == nil, err
	}
	allowed, err := w.downloadPermitted(ctx, c)
	if err != nil {
		return true, err
	}
	if !allowed {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer stop()
		return true, w.releaseBeforeDownload(cleanup, c)
	}
	var asset *string
	code, retry := "download_retry", true
	data, err := w.download(ctx, c.source)
	if err == nil {
		var id string
		id, err = w.assets.SaveOriginal(ctx, c.owner, bytes.NewReader(data))
		if err == nil {
			asset, code, retry = &id, "", false
		} else {
			code = "storage_retry"
		}
	}
	switch {
	case errors.Is(err, errCopyImageSource):
		code, retry = "source_rejected", false
	case errors.Is(err, ErrInvalidOriginal):
		code, retry = "invalid_original", false
	case errors.Is(err, ErrOriginalMismatch):
		code, retry = "storage_mismatch", false
	}
	// A cancelled/ambiguous attempt still consumes one bounded claim.
	// If the DB is unreachable the lease expires and reclaim accounts for it.
	finishCtx, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer stop()
	return true, w.finish(finishCtx, c, asset, code, retry)
}

// The caller owns cancellation. Two independent bounded loops per API
// process; each claim is fenced across processes by PostgreSQL.
func (w *CopyImageWorker) Run(ctx context.Context, logger *log.Logger) {
	if logger == nil {
		logger = log.Default()
	}
	done := make(chan struct{}, 2)
	for i := 0; i < 2; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for ctx.Err() == nil {
				worked, err := w.step(ctx)
				if err != nil && ctx.Err() == nil {
					logger.Print("copy image worker step deferred or failed")
				}
				if worked && err == nil {
					continue
				}
				timer := time.NewTimer(time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}()
	}
	<-done
	<-done
}
