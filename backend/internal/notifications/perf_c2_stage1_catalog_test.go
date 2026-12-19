package notifications

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Test actual migrated AUTH-02 relations under a non-owner role, with all
// temporary grants, role creation and fixture data rolled back. This is
// neither a production role inventory nor a deployment/cutover.
func perfC2StoreModeMigratedPrivileges(t *testing.T, ctx context.Context, p PostgresInbox) {
	t.Helper()
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var pid int
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	role := pgx.Identifier{fmt.Sprintf("perf_c2_mode_reader_%d", pid)}.Sanitize()
	exec("CREATE ROLE " + role + " NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT")
	exec("GRANT USAGE ON SCHEMA app TO " + role)
	exec("INSERT INTO app.meli_store_mode_checks(store_id,owner_user_id,scope_key,evidence_version,state,attempt_count,checked_at,sites) VALUES($1::uuid,$2::uuid,repeat('a',64),1,'verified',0,clock_timestamp(),'[]'::jsonb)", testStoreA, testOwnerA)
	exec("INSERT INTO app.meli_cbt_read_leases(store_id,owner_user_id,lease_id,lease_until) VALUES($1::uuid,$2::uuid,gen_random_uuid(),clock_timestamp()+interval '30 seconds')", testStoreA, testOwnerA)
	for _, table := range []string{"meli_store_mode_checks", "meli_cbt_read_leases"} {
		relation := "app." + table
		var rls, publicGrant, cascade, noPolicy bool
		err := tx.QueryRow(ctx, `SELECT c.relrowsecurity,
			EXISTS(SELECT 1 FROM aclexplode(COALESCE(c.relacl,acldefault('r',c.relowner))) a WHERE a.grantee=0),
			EXISTS(SELECT 1 FROM pg_constraint f WHERE f.conrelid=c.oid AND f.contype='f'
				AND f.confrelid='app.meli_store_connections'::regclass AND f.confdeltype='c'
				AND f.convalidated AND array_length(f.conkey,1)=2),
			NOT EXISTS(SELECT 1 FROM pg_policy pol WHERE pol.polrelid=c.oid)
			FROM pg_class c WHERE c.oid=$1::regclass`, relation).Scan(&rls, &publicGrant, &cascade, &noPolicy)
		if err != nil || !rls || publicGrant || !cascade || !noPolicy {
			t.Fatalf("%s catalog rls=%t public_grant=%t composite_cascade=%t no_policy=%t err=%v", relation, rls, publicGrant, cascade, noPolicy, err)
		}
		for _, query := range []string{"SELECT store_id FROM " + relation, "UPDATE " + relation + " SET store_id=store_id"} {
			exec("SAVEPOINT mode_denied")
			exec("SET LOCAL ROLE " + role)
			_, err := tx.Exec(ctx, query)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("%s expected 42501, got %v", relation, err)
			}
			exec("ROLLBACK TO SAVEPOINT mode_denied")
			exec("RELEASE SAVEPOINT mode_denied")
		}
		// Even an explicit temporary table grant cannot bypass default-deny RLS.
		exec("GRANT SELECT, UPDATE ON " + relation + " TO " + role)
		exec("SET LOCAL ROLE " + role)
		var visible int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+relation).Scan(&visible); err != nil || visible != 0 {
			t.Fatalf("%s RLS visible=%d err=%v", relation, visible, err)
		}
		tag, err := tx.Exec(ctx, "UPDATE "+relation+" SET store_id=store_id")
		if err != nil || tag.RowsAffected() != 0 {
			t.Fatalf("%s RLS update rows=%d err=%v", relation, tag.RowsAffected(), err)
		}
		exec("RESET ROLE")
		var stored int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+relation+" WHERE store_id=$1::uuid AND owner_user_id=$2::uuid", testStoreA, testOwnerA).Scan(&stored); err != nil || stored != 1 {
			t.Fatalf("%s positive control rows=%d err=%v", relation, stored, err)
		}
		t.Logf("C2 P1-03 migrated_relation=%s rls=true public_grant=false composite_cascade=true nonowner_direct=42501 temporary_grant_rls_rows=0 owner_positive=1", relation)
	}
}
