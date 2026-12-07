package meli

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	importRootSeedLimit    = 64
	importRootSeedInterval = time.Minute
	importRootIdleInterval = 15 * time.Second
	importRootBusyInterval = time.Second
)

var errImportRootSchema = errors.New("import root reconciliation schema not ready")

// Check the final Draft migration shape and RLS before starting the worker.
// This is a read-only gate; it never applies or repairs schema.
func (s *Service) CheckImportRootWorkerSchema(ctx context.Context) error {
	rows, err := s.db.Query(ctx, `SELECT owner_user_id,merchant_id,identity_kind,root_item_id,queue_id,state,
 family_id,evidence,observed_at,next_check_at,lease_until,lease_generation,attempts,last_error,read_checkpoint,checkpoint_at
 FROM app.meli_import_root_checks LIMIT 0`)
	if err != nil {
		return err
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var ready bool
	err = s.db.QueryRow(ctx, `SELECT c.relrowsecurity
 AND to_regclass('app.meli_import_root_checks_queue_id_key') IS NOT NULL
 AND to_regclass('app.meli_import_root_checks_global_due_idx') IS NOT NULL
 AND to_regclass('app.meli_import_root_checks_global_lease_idx') IS NOT NULL
 AND to_regclass('app.meli_import_root_checks_checkpoint_at_idx') IS NOT NULL
 FROM pg_class c WHERE c.oid=to_regclass('app.meli_import_root_checks')`).Scan(&ready)
	if err != nil {
		return err
	}
	if !ready {
		return errImportRootSchema
	}
	return nil
}

// Seed only missing work for existing Legacy identity claims, never fetch an
// entire shop's listings. Bound DB insert work; run at most once per minute
// in each worker process. ON CONFLICT preserves existing leases/cooldowns.
func (s *Service) seedDueImportRootChecks(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `INSERT INTO app.meli_import_root_checks(owner_user_id,merchant_id,root_item_id)
 SELECT l.owner_user_id,l.merchant_id,l.identity_value
 FROM app.meli_import_identities l
 JOIN app.meli_store_connections st ON st.owner_user_id=l.owner_user_id AND st.seller_id=l.merchant_id
 WHERE l.identity_kind='legacy' AND st.status='connected' AND st.marketplaces_status='verified'
 AND st.access_token_expires_at>clock_timestamp()+interval '2 minutes'
 AND NOT EXISTS (
 SELECT 1 FROM app.meli_import_root_checks c WHERE c.owner_user_id=l.owner_user_id
 AND c.merchant_id=l.merchant_id AND c.root_item_id=l.identity_value)
 AND NOT EXISTS (
 SELECT 1 FROM app.meli_import_identities f WHERE f.owner_user_id=l.owner_user_id
 AND f.merchant_id=l.merchant_id AND f.own_product_id=l.own_product_id AND f.identity_kind='family')
 ORDER BY l.owner_user_id,l.merchant_id,l.identity_value LIMIT $1 ON CONFLICT DO NOTHING`, importRootSeedLimit)
	return err
}

// Clear abandoned transcripts in bounded batches. Never remove a live
// reader's checkpoint; no identity or scheduling state is changed.
func (s *Service) pruneImportRootCheckpoints(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `WITH stale AS (
 SELECT queue_id FROM app.meli_import_root_checks
 WHERE checkpoint_at<=clock_timestamp()-interval '24 hours'
 AND (state<>'checking' OR lease_until<=clock_timestamp())
 ORDER BY checkpoint_at LIMIT $1 FOR UPDATE SKIP LOCKED
 ) UPDATE app.meli_import_root_checks c SET read_checkpoint=NULL,checkpoint_at=NULL
 FROM stale WHERE c.queue_id=stale.queue_id`, importRootSeedLimit)
	return err
}

// Choose one due merchant, oldest work first. Actual admission is still
// fenced and serialized under the store row lock in claimImportRootCheck.
func (s *Service) runImportRootWorkerStep(parent context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 95*time.Second)
	defer cancel()
	var owner, store string
	err := s.db.QueryRow(ctx, `SELECT c.owner_user_id::text,st.id::text
 FROM app.meli_import_root_checks c JOIN app.meli_store_connections st
 ON st.owner_user_id=c.owner_user_id AND st.seller_id=c.merchant_id
 WHERE st.status='connected' AND st.marketplaces_status='verified'
 AND st.access_token_expires_at>clock_timestamp()+interval '2 minutes'
 AND ((c.state IN ('pending','not_started') AND c.next_check_at<=clock_timestamp())
 OR (c.state='checking' AND c.lease_until<=clock_timestamp()))
 AND NOT EXISTS (
 SELECT 1 FROM app.meli_import_root_checks active
 WHERE active.owner_user_id=c.owner_user_id AND active.merchant_id=c.merchant_id
 AND active.state='checking' AND active.lease_until>clock_timestamp())
 AND NOT EXISTS (
 SELECT 1 FROM app.meli_import_root_checks cooldown
 WHERE cooldown.owner_user_id=c.owner_user_id AND cooldown.merchant_id=c.merchant_id
 AND cooldown.state='pending' AND cooldown.last_error='rate_limited' AND cooldown.next_check_at>clock_timestamp())
 AND NOT EXISTS (
 SELECT 1 FROM app.meli_import_identities l JOIN app.meli_import_identities f
 ON f.owner_user_id=l.owner_user_id AND f.merchant_id=l.merchant_id AND f.own_product_id=l.own_product_id
 WHERE l.owner_user_id=c.owner_user_id AND l.merchant_id=c.merchant_id AND l.identity_kind='legacy'
 AND l.identity_value=c.root_item_id AND f.identity_kind='family')
 ORDER BY CASE WHEN c.state='checking' THEN c.lease_until ELSE c.next_check_at END,c.queue_id
 LIMIT 1`).Scan(&owner, &store)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.reconcileClaimedImportRoot(ctx, owner, store, ListingScope{})
}

// RunImportRootWorker follows the existing single-process worker pattern:
// cancellable bounded steps, delayed idle/retry, sanitized logs. It touches
// only the durable queue of already-imported Legacy roots and never creates
// a product. Root claims are serialized per merchant even across processes.
func (s *Service) RunImportRootWorker(ctx context.Context, logger *log.Logger) {
	if logger == nil {
		logger = log.Default()
	}
	var nextSeed time.Time
	for ctx.Err() == nil {
		if !time.Now().Before(nextSeed) {
			seedCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := errors.Join(s.pruneImportRootCheckpoints(seedCtx), s.seedDueImportRootChecks(seedCtx))
			cancel()
			nextSeed = time.Now().Add(importRootSeedInterval)
			if err != nil && ctx.Err() == nil {
				logger.Print("import root worker seed failed")
			}
		}
		worked, err := s.runImportRootWorkerStep(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logger.Printf("import root worker step result=%s", importRootWorkerErrorCode(err))
		}
		delay := importRootIdleInterval
		if worked {
			delay = importRootBusyInterval
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func importRootWorkerErrorCode(err error) string {
	var rate importRootRateLimit
	switch {
	case errors.As(err, &rate):
		return "rate_limited"
	case errors.Is(err, errImportRootLeaseLost):
		return "lease_changed"
	case errors.Is(err, ErrListingAuthorizationChanged), errors.Is(err, ErrSiteNotAuthorized), errors.Is(err, ErrListingTokenExpired):
		return "authorization_changed"
	case errors.Is(err, ErrImportFreshEvidenceRequired), errors.Is(err, errImportCheckpointLimit):
		return "fresh_evidence_required"
	case errors.Is(err, ErrImportSourceBudgetExceeded):
		return "budget_exhausted"
	case errors.Is(err, ErrImportMigrationPending), errors.Is(err, ErrImportHistoryRequired), errors.Is(err, ErrImportSourceIncomplete):
		return "evidence_incomplete"
	default:
		return "worker_step_error"
	}
}
