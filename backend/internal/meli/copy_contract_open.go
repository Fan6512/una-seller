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
func PublishInitialCopyContract(ctx context.Context, pool *pgxpool.Pool, cfg CopyControlConfig, apply bool) error {
	return openCopyContract(ctx, pool, cfg, apply, false)
}

// ReopenDrainedCopyContract releases maintenance after a successful migration
// or approved maintenance window. It accepts only the existing exact published
// policy and fully drained history. It never resolves an ambiguous send, changes
// a policy, resets an epoch, or starts a Worker. The same offline isolation,
// actual database mode and approval requirements as initial publication apply.
func ReopenDrainedCopyContract(ctx context.Context, pool *pgxpool.Pool, cfg CopyControlConfig, apply bool) error {
	return openCopyContract(ctx, pool, cfg, apply, true)
}

func openCopyContract(ctx context.Context, pool *pgxpool.Pool, cfg CopyControlConfig, apply, reopen bool) error {
	operation := "initial copy contract"
	if reopen {
		operation = "copy contract maintenance reopen"
	}
	denied := func(reason string) error { return errors.New(operation + " denied: " + reason) }
	if pool == nil || !cfg.Configured || cfg.Mode != "on" || cfg.PolicyVersion <= 0 ||
		cfg.access == nil || !cfg.access.matches(copycontrol.ExecutionPolicy{
		Version: cfg.PolicyVersion, Digest: cfg.PolicyDigest, Mode: cfg.Mode,
	}) || (cfg.SessionMode != copycontrol.SessionDirect && cfg.SessionMode != copycontrol.SessionVerified) {
		return denied("explicit ON policy and verified session required")
	}
	if !reopen && cfg.PolicyVersion != 1 {
		return denied("initial policy version must be one")
	}
	acquired, err := pool.Acquire(ctx)
	if err != nil {
		return denied("database connection unavailable")
	}
	conn := acquired.Hijack()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(cleanup)
	}()
	id, err := copycontrol.TryWorkerLock(ctx, conn)
	if err != nil {
		return denied("worker lock unavailable")
	}
	// The common worker lock excludes migrations while checking the actual
	// task-kind, continuation, runtime guard and privilege contract.
	s := &Service{db: pool}
	if s.checkBatchWorkerSchema(ctx) != nil || s.checkCopyWorkerEpochSchema(ctx) != nil {
		return denied("required schema or runtime guards unavailable")
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return denied("transaction unavailable")
	}
	defer tx.Rollback(ctx)
	// Do not accept a falsely empty table due to RLS filtering. PostgreSQL
	// raises an error if a filter would otherwise hide rows; no grants change.
	if _, err := tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
		return denied("complete database visibility could not be verified")
	}
	// Take an exact snapshot under the exclusive row lock. Only maintenance
	// may change when reopening a used contract; every other field is fenced
	// by the compare-and-set below, including the holder and cooldown.
	var ready bool
	var snapshot string
	err = tx.QueryRow(ctx, `SELECT maintenance AND mode='off' AND healthy_until IS NULL
 AND pending_attempt_id IS NULL AND pending_epoch IS NULL AND pending_lane IS NULL
 AND pending_task_id IS NULL AND pending_started_at IS NULL
 AND CASE WHEN $1::boolean THEN
  contract_version=$2 AND policy_version=$3 AND policy_digest=$4
  AND ((epoch=0 AND holder_pid IS NULL AND holder_backend_start IS NULL)
    OR (epoch>0 AND holder_pid>0 AND holder_backend_start IS NOT NULL))
 ELSE
  epoch=0 AND holder_pid IS NULL AND holder_backend_start IS NULL
  AND contract_version=0 AND policy_version=0 AND policy_digest=''
  AND cooldown_until='-infinity'::timestamptz
 END, to_jsonb(w)::text
 FROM app.meli_copy_worker_epoch w WHERE singleton FOR UPDATE NOWAIT`,
		reopen, copycontrol.WorkerContractVersion, cfg.PolicyVersion, cfg.PolicyDigest).Scan(&ready, &snapshot)
	if err != nil || !ready {
		if reopen {
			return denied("runtime row is not in maintenance with exact configured policy and no pending attempt; investigate, do not reset it")
		}
		return denied("runtime row is not pristine; investigate, do not reset it")
	}
	// Fail fast on concurrent writers. An actual stop/old-process isolation
	// receipt is still required, since an idle old process can evade SQL locks.
	if _, err := tx.Exec(ctx, `LOCK TABLE app.meli_copy_tasks, app.meli_copy_batches,
 app.meli_copy_batch_groups, app.meli_copy_batch_selections, app.meli_copy_batch_group_evidence,
 app.meli_copy_worker_send_receipts IN SHARE MODE NOWAIT`); err != nil {
		return denied("copy-domain lock unavailable")
	}
	var safe bool
	if reopen {
		// Terminal evidence is preserved, not erased. An expired lease alone
		// is not proof of settlement; all execution and recovery state must
		// already have been cleared by the ordinary durable state machine.
		err = tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM app.meli_copy_tasks
 WHERE state NOT IN ('completed','needs_review','cancelled','resolved') OR finished_at IS NULL
 OR lease_token IS NOT NULL OR lease_until IS NOT NULL OR checkpoint IS NOT NULL
 OR identity_recovery_state IS NOT NULL OR settlement_reason IS NOT NULL)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batches
 WHERE state NOT IN ('completed','partial','needs_review','cancelled') OR finished_at IS NULL OR paused_at IS NOT NULL)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_groups
 WHERE state NOT IN ('completed','blocked','needs_review','cancelled') OR finished_at IS NULL)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_selections
 WHERE state NOT IN ('grouped','unresolved','rejected','needs_review','cancelled'))`).Scan(&safe)
		if err != nil || !safe {
			return denied("copy domain has nonterminal work, unresolved leases or unreadable state; investigate, do not clear it")
		}
	} else {
		err = tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM app.meli_copy_tasks)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batches)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_groups)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_selections)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_group_evidence)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_worker_send_receipts)`).Scan(&safe)
		if err != nil || !safe {
			return denied("nonempty or unreadable copy domain; investigate, do not clear it")
		}
	}
	// Require every exact allowlisted owner/store to exist and be currently
	// connected with verified mappings. Keep those rows locked through commit.
	for _, key := range cfg.access.keys {
		var found string
		err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE (owner_user_id::text||'/'||id::text)=$1 AND status='connected'
 AND marketplaces_status='verified' FOR SHARE NOWAIT`, key).Scan(&found)
		if err != nil {
			return denied("allowlisted store is not connected and verified or is locked")
		}
	}
	if err := copycontrol.VerifyWorkerLock(ctx, conn, id); err != nil {
		return denied("session lock lost")
	}
	if !apply {
		if err := tx.Rollback(ctx); err != nil {
			return errors.New(operation + " check could not confirm rollback")
		}
		return nil
	}
	// Both operations leave runtime mode OFF and health NULL. Reopen modifies
	// just maintenance; the first publication also binds the approved policy.
	stmt := `UPDATE app.meli_copy_worker_epoch w SET maintenance=false
 WHERE singleton AND to_jsonb(w)=$1::jsonb`
	args := []any{snapshot}
	if !reopen {
		stmt = `UPDATE app.meli_copy_worker_epoch w
 SET contract_version=$2,maintenance=false,policy_version=$3,policy_digest=$4
 WHERE singleton AND to_jsonb(w)=$1::jsonb`
		args = append(args, copycontrol.WorkerContractVersion, cfg.PolicyVersion, cfg.PolicyDigest)
	}
	tag, err := tx.Exec(ctx, stmt, args...)
	if err != nil || tag.RowsAffected() != 1 {
		return denied("guarded update failed")
	}
	if err := copycontrol.VerifyWorkerLock(ctx, conn, id); err != nil {
		return denied("session lock lost before commit")
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.New(operation + " commit unconfirmed: inspect authoritative runtime row; do not retry blindly")
	}
	return nil
}
