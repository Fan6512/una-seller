package migrations

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStoreMode0047ConstraintsAndOwnerIsolationPG17(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatal("requires a disposable _test database")
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 2; i++ {
		if err := Apply(ctx, db); err != nil {
			t.Fatalf("migration replay %d: %v", i+1, err)
		}
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var owner, other, store string
	if err := tx.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&other); err != nil {
		t.Fatal(err)
	}
	seller := fmt.Sprintf("mode-test-%d", time.Now().UnixNano())
	if err := tx.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status)
 VALUES($1::uuid,$2,'disconnected') RETURNING id::text`, owner, seller).Scan(&store); err != nil {
		t.Fatal(err)
	}
	const insertMode = `INSERT INTO app.meli_store_mode_checks
 (store_id,owner_user_id,scope_key,evidence_version,state,attempt_count,lease_id,lease_until,retry_at,checked_at,sites)
 VALUES($1::uuid,$2::uuid,repeat('a',64),1,`
	// Test real constraint failures in savepoints, not just SQL text.
	reject := func(name, sql, code string, args ...any) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			sp, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer sp.Rollback(context.Background())
			_, err = sp.Exec(ctx, sql, args...)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != code {
				t.Fatalf("expected constraint %s, got %v", code, err)
			}
		})
	}
	reject("wrong_owner", insertMode+"'paused',5,NULL,NULL,NULL,NULL,NULL)", "23503", store, other)
	reject("paused_retry", insertMode+"'paused',5,NULL,NULL,now(),NULL,NULL)", "23514", store, owner)
	reject("attempt_overflow", insertMode+"'verifying',6,gen_random_uuid(),now(),NULL,NULL,NULL)", "23514", store, owner)
	reject("verified_without_evidence", insertMode+"'verified',0,NULL,NULL,NULL,now(),NULL)", "23514", store, owner)
	reject("failed_without_deadline", insertMode+"'failed',1,NULL,NULL,NULL,NULL,NULL)", "23514", store, owner)
	reject("verifying_without_lease", insertMode+"'verifying',1,NULL,NULL,NULL,NULL,NULL)", "23514", store, owner)
	reject("common_lease_wrong_owner", `INSERT INTO app.meli_cbt_read_leases(store_id,owner_user_id,lease_id,lease_until)
 VALUES($1::uuid,$2::uuid,gen_random_uuid(),now())`, "23503", store, other)
	if _, err := tx.Exec(ctx, insertMode+"'verifying',1,gen_random_uuid(),now()+interval '30 seconds',NULL,NULL,NULL)", store, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_store_mode_checks SET state='failed',lease_id=NULL,lease_until=NULL,retry_at=now()
 WHERE store_id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_store_mode_checks SET state='paused',attempt_count=5,retry_at=NULL
 WHERE store_id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_store_mode_checks SET state='verified',attempt_count=0,checked_at=now(),sites='[]'::jsonb
 WHERE store_id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	const insertLease = `INSERT INTO app.meli_cbt_read_leases(store_id,owner_user_id,lease_id,lease_until)
 VALUES($1::uuid,$2::uuid,gen_random_uuid(),now())`
	if _, err := tx.Exec(ctx, insertLease, store, owner); err != nil {
		t.Fatal(err)
	}
	reject("duplicate_shared_lease", insertLease, "23505", store, owner)
	for _, table := range []string{"meli_store_mode_checks", "meli_cbt_read_leases"} {
		var rls bool
		if err := tx.QueryRow(ctx, `SELECT c.relrowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='app' AND c.relname=$1`, table).Scan(&rls); err != nil || !rls {
			t.Fatalf("RLS disabled for %s: %v", table, err)
		}
	}
	// A deliberately granted nonprivileged role still sees no rows (RLS).
	role := pgx.Identifier{fmt.Sprintf("mode_probe_%d", time.Now().UnixNano())}.Sanitize()
	for _, sql := range []string{"CREATE ROLE " + role + " NOLOGIN", "GRANT USAGE ON SCHEMA app TO " + role,
		"GRANT SELECT ON app.meli_store_mode_checks,app.meli_cbt_read_leases TO " + role, "SET LOCAL ROLE " + role} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"meli_store_mode_checks", "meli_cbt_read_leases"} {
		var count int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM app."+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("unprivileged access to %s: %d %v", table, count, err)
		}
	}
}
