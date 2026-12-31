package notifications

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Isolated stage-2 backfill contract. This deliberately has no production
// caller or activation switch. The eventual migration must first revoke old
// writers and drain them; a transaction fence alone cannot enforce that after
// commit. No legacy lease or operation result is inferred from history.
func b1bBackfillCandidateTx(ctx context.Context, tx pgx.Tx) error {
	ok, err := b1bLockWriterExclusiveTry(ctx, tx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrB1BRecoveryFenceBusy
	}
	// Maintenance only: refuse rather than wait for a legacy writer, including
	// one that does not yet participate in the advisory writer protocol.
	// Cover the same protected relations as b1bCheckLegacyRole, including
	// cooldown/discovery-only transactions that need not touch a job.
	if _, err := tx.Exec(ctx, `LOCK TABLE app.meli_store_connections,
		app.meli_notification_inbox, app.meli_notification_jobs,
		app.meli_notification_cooldowns, app.meli_order_discovery,
		app.meli_missed_feed_replay, app.meli_order_read_coordination,
		app.wh_b1b_global, app.wh_b1b_bucket, app.wh_b1b_bucket_version,
		app.wh_b1b_proof, app.wh_b1b_app_config, app.wh_b1b_intent,
		app.wh_b1b_intent_waiter IN ACCESS EXCLUSIVE MODE NOWAIT`); err != nil {
		return err
	}
	var blocked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM app.meli_notification_jobs
		WHERE wh_b1b_bucket_id IS NULL AND
			(lease_token IS NOT NULL OR lease_until IS NOT NULL OR
			 wh_b1b_auth_revision IS NOT NULL OR
			 (dead_at IS NULL AND attempts >= $1)))`, b1bMaxAttempts).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("%w: unresolved legacy execution", ErrB1BReconcileRequired)
	}
	// A null attribution in a previously retired scope is ambiguous. Never
	// attach historical rows to a new epoch simply because it is active now.
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM app.meli_notification_inbox i
		JOIN app.wh_b1b_bucket b USING (store_id,owner_user_id,application_id)
		WHERE i.wh_b1b_bucket_id IS NULL AND b.status='retired'
		UNION ALL
		SELECT 1 FROM app.meli_notification_jobs j
		JOIN app.wh_b1b_bucket b USING (store_id,owner_user_id,application_id)
		WHERE j.wh_b1b_bucket_id IS NULL AND b.status='retired')`).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("%w: ambiguous historical bucket", ErrB1BReconcileRequired)
	}
	var buckets []string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(array_agg(id::text ORDER BY id),'{}'::text[])
		FROM app.wh_b1b_bucket`).Scan(&buckets); err != nil {
		return err
	}
	for _, id := range buckets {
		b, err := b1bGetBucket(ctx, tx, id)
		if err != nil {
			return err
		}
		if b.Status == "active" {
			var official, compensation, active, dead int
			if err := tx.QueryRow(ctx, `WITH attached AS (
				UPDATE app.meli_notification_inbox SET wh_b1b_bucket_id=$1
				WHERE wh_b1b_bucket_id IS NULL AND
					(store_id,owner_user_id,application_id)=($2::uuid,$3::uuid,$4::text)
				RETURNING source)
				SELECT count(*) FILTER (WHERE source<>'compensation'),
					count(*) FILTER (WHERE source='compensation') FROM attached`,
				b.ID, b.StoreID, b.OwnerID, b.AppID).Scan(&official, &compensation); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `WITH attached AS (
				UPDATE app.meli_notification_jobs SET wh_b1b_bucket_id=$1
				WHERE wh_b1b_bucket_id IS NULL AND
					(store_id,owner_user_id,application_id)=($2::uuid,$3::uuid,$4::text)
				RETURNING dead_at)
				SELECT count(*) FILTER (WHERE dead_at IS NULL),
					count(*) FILTER (WHERE dead_at IS NOT NULL) FROM attached`,
				b.ID, b.StoreID, b.OwnerID, b.AppID).Scan(&active, &dead); err != nil {
				return err
			}
			// No existing counters are overwritten and no Proof is fabricated:
			// only newly attached active jobs reserve future recovery space.
			if official+compensation+active+dead > 0 {
				tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
					official_used=official_used+$2,compensation_used=compensation_used+$3,
					active_used=active_used+$4,dead_used=dead_used+$5,
					proof_recovery_reserved=proof_recovery_reserved+$4
					WHERE id=$1 AND status='active'
					  AND official_used+$2<=official_limit
					  AND compensation_used+$3<=compensation_limit
					  AND active_used+$4<=active_limit
					  AND active_used+dead_used+$4+$5<=envelope
					  AND proof_used+proof_normal_reserved+proof_recovery_reserved+$4+
					    CASE WHEN proof_recovery_reserved+$4>0 THEN $6::integer ELSE 0 END<=proof_limit`,
					b.ID, official, compensation, active, dead, b1bCMinUnits)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return fmt.Errorf("%w: B1B legacy backfill exceeds approved allocation", ErrCapacity)
				}
			}
		}
		if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
			return err
		}
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM app.meli_notification_inbox WHERE wh_b1b_bucket_id IS NULL
		UNION ALL
		SELECT 1 FROM app.meli_notification_jobs WHERE wh_b1b_bucket_id IS NULL)`).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("%w: legacy rows lack approved bucket", ErrB1BReconcileRequired)
	}
	// Validate even an empty database with no buckets, where per-bucket
	// reconciliation would not otherwise check the global allocation.
	if err := tx.QueryRow(ctx, `WITH expected(kind,allocated) AS (
		SELECT 'official',COALESCE(sum(official_limit),0) FROM app.wh_b1b_bucket
		UNION ALL SELECT 'compensation',COALESCE(sum(compensation_limit),0) FROM app.wh_b1b_bucket
		UNION ALL SELECT 'job',COALESCE(sum(envelope),0) FROM app.wh_b1b_bucket
	)
	SELECT EXISTS (SELECT 1 FROM expected e LEFT JOIN app.wh_b1b_global g
		ON g.resource_kind=e.kind WHERE g.allocated IS DISTINCT FROM e.allocated)
		OR (SELECT count(*) FROM app.wh_b1b_global)<>3
		OR (SELECT sum(allocated) FROM app.wh_b1b_global WHERE resource_kind IN ('official','compensation'))>20000`).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return ErrB1BReconcileRequired
	}
	return nil
}

// b1bSealBackfilledCandidateTx is an isolated final attribution step, not an
// activation switch. The caller must independently certify the complete
// resource inventory and revoke/drain every legacy writer (including
// indirect function writers) before this maintenance transaction.
// Any error requires rollback; never commit a partial backfill or seal.
func b1bSealBackfilledCandidateTx(ctx context.Context, tx pgx.Tx, budget b1bConnectionBudget, runtimeRole, maintenanceRole string, legacyRoles []string) error {
	var database string
	if err := tx.QueryRow(ctx, "SELECT current_database()").Scan(&database); err != nil {
		return err
	}
	if err := b1bValidateCutoverBudget(budget, runtimeRole, maintenanceRole, database, legacyRoles); err != nil {
		return err
	}
	for _, role := range []string{runtimeRole, maintenanceRole} {
		if err := b1bCheckSealedRuntimeRole(ctx, tx, role); err != nil {
			return err
		}
	}
	for _, role := range legacyRoles {
		// A zero bound must not contradict even the current database state.
		// This negative check does not prove future non-reconnect or pool drain.
		for _, pool := range budget.Pools {
			if pool.User != role || pool.Database != database || *pool.BackendPeak != 0 {
				continue
			}
			var present bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity
				WHERE datname=current_database() AND usename=$1 AND backend_type='client backend'
			)`, role).Scan(&present); err != nil {
				return err
			}
			if present {
				return fmt.Errorf("%w: legacy zero budget contradicts live backend", ErrB1BReconcileRequired)
			}
		}
		if err := b1bCheckLegacyRole(ctx, tx, role); err != nil {
			return err
		}
		if err := b1bCheckNoIndirectDefiner(ctx, tx, role); err != nil {
			return err
		}
	}
	if err := b1bBackfillCandidateTx(ctx, tx); err != nil {
		return err
	}
	// The exclusive writer/table locks acquired by backfill remain held.
	// Reject old inserts without attribution even if a grant is accidentally
	// restored; this is not sufficient to prevent legacy updates or deletes.
	if _, err := tx.Exec(ctx, `ALTER TABLE app.meli_notification_inbox
		ALTER COLUMN wh_b1b_bucket_id SET NOT NULL`); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `ALTER TABLE app.meli_notification_jobs
		ALTER COLUMN wh_b1b_bucket_id SET NOT NULL`)
	return err
}
