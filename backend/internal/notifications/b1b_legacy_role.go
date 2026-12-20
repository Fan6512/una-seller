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
			'app.wh_b1b_global'::regclass,
			'app.wh_b1b_bucket'::regclass,
			'app.wh_b1b_bucket_version'::regclass,
			'app.wh_b1b_proof'::regclass]) AS oid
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
