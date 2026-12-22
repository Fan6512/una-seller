package meli

import (
	"context"
	"errors"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PublishInitialCopyContract is an offline operator entry point, never called
// by normal API startup. The caller must stop and isolate every older API and
// Worker process and verify the actual database connection mode first. The
// advisory lock only excludes cooperating processes, not older binaries.
// This command deliberately supports a pristine, never-used copy domain only.
// It does not start a Worker, enable admission, reset epochs or clear evidence.
func PublishInitialCopyContract(ctx context.Context, pool *pgxpool.Pool, cfg CopyControlConfig, apply bool) error {
	if pool == nil || !cfg.Configured || cfg.Mode != "on" || cfg.PolicyVersion != 1 ||
		cfg.access == nil || !cfg.access.matches(copycontrol.ExecutionPolicy{
		Version: cfg.PolicyVersion, Digest: cfg.PolicyDigest, Mode: cfg.Mode,
	}) || (cfg.SessionMode != copycontrol.SessionDirect && cfg.SessionMode != copycontrol.SessionVerified) {
		return errors.New("initial copy contract denied: explicit ON policy version one and verified session required")
	}
	acquired, err := pool.Acquire(ctx)
	if err != nil {
		return errors.New("initial copy contract denied: database connection unavailable")
	}
	conn := acquired.Hijack()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(cleanup)
	}()
	id, err := copycontrol.TryWorkerLock(ctx, conn)
	if err != nil {
		return errors.New("initial copy contract denied: worker lock unavailable")
	}
	// The common worker lock excludes migrations while checking the actual
	// task-kind, continuation, runtime guard and privilege contract.
	s := &Service{db: pool}
	if s.checkBatchWorkerSchema(ctx) != nil || s.checkCopyWorkerEpochSchema(ctx) != nil {
		return errors.New("initial copy contract denied: required schema or runtime guards unavailable")
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return errors.New("initial copy contract denied: transaction unavailable")
	}
	defer tx.Rollback(ctx)
	// Do not accept a falsely empty table due to RLS filtering. PostgreSQL
	// raises an error if a filter would otherwise hide rows; no grants change.
	if _, err := tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
		return errors.New("initial copy contract denied: complete database visibility could not be verified")
	}
	var initial bool
	err = tx.QueryRow(ctx, `SELECT epoch=0 AND holder_pid IS NULL AND holder_backend_start IS NULL
 AND maintenance AND contract_version=0 AND mode='off' AND healthy_until IS NULL
 AND policy_version=0 AND policy_digest='' AND pending_attempt_id IS NULL
 AND cooldown_until='-infinity'::timestamptz
 FROM app.meli_copy_worker_epoch WHERE singleton FOR UPDATE`).Scan(&initial)
	if err != nil || !initial {
		return errors.New("initial copy contract denied: runtime row is not pristine; investigate, do not reset it")
	}
	// Fail fast on concurrent writers. An actual stop/old-process isolation
	// receipt is still required, since an idle old process can evade SQL locks.
	if _, err := tx.Exec(ctx, `LOCK TABLE app.meli_copy_tasks, app.meli_copy_batches,
 app.meli_copy_batch_groups, app.meli_copy_batch_selections, app.meli_copy_batch_group_evidence,
 app.meli_copy_worker_send_receipts IN SHARE MODE NOWAIT`); err != nil {
		return errors.New("initial copy contract denied: copy-domain lock unavailable")
	}
	var empty bool
	err = tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM app.meli_copy_tasks)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batches)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_groups)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_selections)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_group_evidence)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_worker_send_receipts)`).Scan(&empty)
	if err != nil || !empty {
		return errors.New("initial copy contract denied: nonempty or unreadable copy domain; investigate, do not clear it")
	}
	// Require every exact allowlisted owner/store to exist and be currently
	// connected with verified mappings. Keep those rows locked through commit.
	for _, key := range cfg.access.keys {
		var found string
		err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE (owner_user_id::text||'/'||id::text)=$1 AND status='connected'
 AND marketplaces_status='verified' FOR SHARE`, key).Scan(&found)
		if err != nil {
			return errors.New("initial copy contract denied: allowlisted store is not connected and verified")
		}
	}
	if err := copycontrol.VerifyWorkerLock(ctx, conn, id); err != nil {
		return errors.New("initial copy contract denied: session lock lost")
	}
	if !apply {
		// A check does not publish anything, even on a fully ready database.
		if err := tx.Rollback(ctx); err != nil {
			return errors.New("initial copy contract check could not confirm rollback")
		}
		return nil
	}
	// Bind the exact approved policy now so a different policy digest cannot
	// be substituted by the first Worker. Mode and health remain OFF/NULL.
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET contract_version=$1,maintenance=false,policy_version=$2,policy_digest=$3
 WHERE singleton AND epoch=0 AND maintenance AND contract_version=0
 AND mode='off' AND pending_attempt_id IS NULL`, copycontrol.WorkerContractVersion, cfg.PolicyVersion, cfg.PolicyDigest)
	if err != nil || tag.RowsAffected() != 1 {
		return errors.New("initial copy contract denied: guarded update failed")
	}
	if err := copycontrol.VerifyWorkerLock(ctx, conn, id); err != nil {
		return errors.New("initial copy contract denied: session lock lost before commit")
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.New("initial copy contract commit unconfirmed: inspect authoritative runtime row; do not retry blindly")
	}
	return nil
}
