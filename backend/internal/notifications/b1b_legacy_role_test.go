package notifications

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestWHPerfB1B04LegacyRolePreflight(t *testing.T) {
	ctx, p := b1bSetup(t)
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(q string) {
		t.Helper()
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	requireBlocked := func(role string) {
		t.Helper()
		if err := b1bCheckLegacyRole(ctx, tx, role); !errors.Is(err, ErrB1BReconcileRequired) {
			t.Fatalf("unfenced role %s: %v", role, err)
		}
	}
	requireBlocked("wh_b1b_missing_legacy_role")
	exec("CREATE ROLE wh_b1b_legacy_probe NOLOGIN NOSUPERUSER NOBYPASSRLS")
	exec("CREATE ROLE wh_b1b_legacy_group NOLOGIN NOSUPERUSER NOBYPASSRLS")
	exec("GRANT wh_b1b_legacy_group TO wh_b1b_legacy_probe WITH INHERIT FALSE")
	exec("GRANT USAGE ON SCHEMA app TO wh_b1b_legacy_probe, wh_b1b_legacy_group")
	exec("GRANT UPDATE ON app.meli_notification_jobs TO wh_b1b_legacy_group")
	// Even a NOINHERIT membership can be used via SET ROLE.
	requireBlocked("wh_b1b_legacy_probe")
	exec("SET LOCAL ROLE wh_b1b_legacy_group")
	exec("UPDATE app.meli_notification_jobs SET wh_b1b_bucket_id=NULL WHERE false")
	exec("RESET ROLE")
	exec("REVOKE UPDATE ON app.meli_notification_jobs FROM wh_b1b_legacy_group")
	exec("GRANT UPDATE (wh_b1b_auth_revision) ON app.meli_store_connections TO wh_b1b_legacy_probe")
	requireBlocked("wh_b1b_legacy_probe")
	exec("REVOKE UPDATE (wh_b1b_auth_revision) ON app.meli_store_connections FROM wh_b1b_legacy_probe")
	exec("GRANT TRUNCATE ON app.wh_b1b_proof TO wh_b1b_legacy_probe")
	requireBlocked("wh_b1b_legacy_probe")
	exec("REVOKE TRUNCATE ON app.wh_b1b_proof FROM wh_b1b_legacy_probe")
	for _, rel := range []string{"meli_missed_feed_replay", "meli_order_read_coordination", "wh_b1b_intent_waiter"} {
		exec("GRANT UPDATE ON app." + rel + " TO wh_b1b_legacy_probe")
		requireBlocked("wh_b1b_legacy_probe")
		exec("REVOKE UPDATE ON app." + rel + " FROM wh_b1b_legacy_probe")
	}
	exec("ALTER ROLE wh_b1b_legacy_probe BYPASSRLS")
	requireBlocked("wh_b1b_legacy_probe")
	exec("ALTER ROLE wh_b1b_legacy_probe NOBYPASSRLS")
	if err := b1bCheckLegacyRole(ctx, tx, "wh_b1b_legacy_probe"); err != nil {
		t.Fatalf("revoked fixture role: %v", err)
	}
	for _, role := range []string{"wh_b1b_legacy_probe", "wh_b1b_legacy_group"} {
		exec("SET LOCAL ROLE " + role)
		exec("SAVEPOINT old_write")
		_, err := tx.Exec(ctx, "UPDATE app.meli_notification_jobs SET wh_b1b_bucket_id=NULL WHERE false")
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("legacy direct DML after revoke: %v", err)
		}
		exec("ROLLBACK TO SAVEPOINT old_write")
		exec("RELEASE SAVEPOINT old_write")
		exec("RESET ROLE")
	}
}
