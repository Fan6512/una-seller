package notifications

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Isolated cutover preflight: reject a legacy identity that still has direct
// or membership-derived write privileges on protected relations. This is only
// one prerequisite; callers must separately revoke indirect function writers,
// drain old transactions, and account for every actual login identity.
func b1bCheckLegacyRole(ctx context.Context, tx pgx.Tx, role string) error {
	if role == "" {
		return ErrB1BInvalidInput
	}
	var unsafe bool
	err := tx.QueryRow(ctx, `WITH legacy AS (
		SELECT oid FROM pg_roles WHERE rolname=$1
	), reachable AS (
		SELECT r.* FROM pg_roles r, legacy l
		WHERE r.oid=l.oid OR pg_has_role(l.oid,r.oid,'MEMBER')
	), protected AS (
		SELECT unnest(ARRAY[
			'app.meli_store_connections'::regclass,
			'app.meli_notification_inbox'::regclass,
			'app.meli_notification_jobs'::regclass,
			'app.meli_notification_cooldowns'::regclass,
			'app.meli_order_discovery'::regclass,
			'app.meli_missed_feed_replay'::regclass,
			'app.meli_order_read_coordination'::regclass,
			'app.wh_b1b_global'::regclass,
			'app.wh_b1b_bucket'::regclass,
			'app.wh_b1b_bucket_version'::regclass,
			'app.wh_b1b_proof'::regclass,
			'app.wh_b1b_app_config'::regclass,
			'app.wh_b1b_intent'::regclass,
			'app.wh_b1b_intent_waiter'::regclass]) AS oid
	)
	SELECT NOT EXISTS (SELECT 1 FROM legacy)
		OR EXISTS (
			SELECT 1 FROM reachable r WHERE r.rolsuper OR r.rolbypassrls
				OR r.rolcreaterole OR r.rolreplication
				OR has_schema_privilege(r.oid,'app','CREATE')
		)
		OR EXISTS (
			SELECT 1 FROM reachable r CROSS JOIN protected p
			JOIN pg_class c ON c.oid=p.oid
			WHERE r.oid=c.relowner
				OR has_table_privilege(r.oid,p.oid,'INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
				OR has_any_column_privilege(r.oid,p.oid,'INSERT,UPDATE,REFERENCES')
		)`, role).Scan(&unsafe)
	if err != nil {
		return err
	}
	if unsafe {
		return fmt.Errorf("%w: legacy role is absent or retains protected write authority", ErrB1BReconcileRequired)
	}
	return nil
}

// b1bCheckNoIndirectDefiner rejects callable non-system SECURITY DEFINER
// routines during the sealed, no-writer interval. This deliberately permits
// no exception yet; stage 3 must design and authorize narrow writer functions.
// It is not an inventory of triggers, cascades or external privileged logins.
func b1bCheckNoIndirectDefiner(ctx context.Context, tx pgx.Tx, role string) error {
	var unsafe bool
	err := tx.QueryRow(ctx, `WITH reachable AS (
		SELECT r.oid FROM pg_roles r, pg_roles l
		WHERE l.rolname=$1 AND (r.oid=l.oid OR pg_has_role(l.oid,r.oid,'MEMBER'))
	)
	SELECT EXISTS (
		SELECT 1 FROM reachable r CROSS JOIN pg_proc p
		JOIN pg_namespace n ON n.oid=p.pronamespace
		WHERE p.prosecdef AND n.nspname NOT IN ('pg_catalog','information_schema')
			AND p.prorettype NOT IN ('trigger'::regtype,'event_trigger'::regtype)
			AND has_schema_privilege(r.oid,n.oid,'USAGE')
			AND has_function_privilege(r.oid,p.oid,'EXECUTE')
	)`, role).Scan(&unsafe)
	if err != nil {
		return err
	}
	if unsafe {
		return fmt.Errorf("%w: callable indirect definer authority", ErrB1BReconcileRequired)
	}
	return nil
}

// b1bCheckSealedRuntimeRole requires an actual separate LOGIN that cannot
// acquire the current migration identity or directly/indirectly write the
// protected tables during phase 2 and has a positive connection limit <=3.
// It does not grant runtime write access.
func b1bCheckSealedRuntimeRole(ctx context.Context, tx pgx.Tx, role string) error {
	if err := b1bCheckLegacyRole(ctx, tx, role); err != nil {
		return err
	}
	var safe bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM pg_roles r
		WHERE r.rolname=$1 AND r.rolcanlogin AND NOT r.rolcreatedb
			AND r.rolconnlimit BETWEEN 1 AND 3
			AND r.rolname<>current_user AND NOT pg_has_role(r.oid,current_user::regrole,'MEMBER')
	)`, role).Scan(&safe)
	if err != nil {
		return err
	}
	if !safe {
		return fmt.Errorf("%w: runtime/maintenance login is not separate from migration or is unbounded", ErrB1BReconcileRequired)
	}
	return b1bCheckNoIndirectDefiner(ctx, tx, role)
}
