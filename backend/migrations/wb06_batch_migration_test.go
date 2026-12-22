package migrations

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Use a separate disposable database with the actual 0039 table and 0043
// migration. Never change or drop objects in the configured test database.
func TestWB06D34BPopulatedLegacyMigrationReplay(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatal("requires a disposable _test database")
	}
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	name := fmt.Sprintf("wb06d34b_%d_test", time.Now().UnixNano())
	identifier := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+identifier); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP DATABASE "+identifier); err != nil {
			t.Error(err)
		}
	}()
	target := cfg.ConnConfig.Copy()
	target.Database = name
	conn, err := pgx.ConnectConfig(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, sql := range []string{
		initialSQL, ownProductsSQL,
		"ALTER TABLE app.own_products ADD UNIQUE(id,owner_user_id)",
		wb06CopyTasksSQL,
	} {
		if _, err := conn.PgConn().Exec(ctx, sql).ReadAll(); err != nil {
			t.Fatal(err)
		}
	}
	const rows = 10000
	var owner string
	if err := conn.QueryRow(ctx, `INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id)
 SELECT $1::uuid,gen_random_uuid(),gen_random_uuid(),'12345','987654','MLB','remote','MLB'||n::text
 FROM generate_series(1,$2::integer) n`, owner, rows); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		t.Helper()
		var count, invalid int
		var fingerprint string
		if err := conn.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE NOT convalidated),
 string_agg(oid::text||':'||conname||':'||pg_get_constraintdef(oid),E'\n' ORDER BY conname)
 FROM pg_constraint WHERE conrelid='app.meli_copy_tasks'::regclass AND conname IN
 ('meli_copy_tasks_state_v2_check','meli_copy_tasks_finished_at_null_v2_check',
 'meli_copy_tasks_finished_at_active_v2_check','meli_copy_tasks_terminal_checkpoint_v2_check',
 'meli_copy_tasks_kind_state_check','meli_copy_tasks_kind_association_check',
 'meli_copy_tasks_provider_get_attempts_check','meli_copy_tasks_batch_owner_fk','meli_copy_tasks_batch_group_owner_fk')`).
			Scan(&count, &invalid, &fingerprint); err != nil || count != 9 || invalid != 0 {
			t.Fatalf("constraint inventory count=%d invalid=%d err=%v", count, invalid, err)
		}
		return fingerprint
	}
	apply := func(label string) time.Duration {
		t.Helper()
		start := time.Now()
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := conn.PgConn().Exec(ctx, wb06BatchSchemaSQL).ReadAll(); err != nil {
			t.Fatal(err)
		}
		var modes string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(string_agg(mode,',' ORDER BY mode),'none')
 FROM pg_locks WHERE pid=pg_backend_pid() AND relation='app.meli_copy_tasks'::regclass AND granted`).Scan(&modes); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(start)
		t.Logf("0043 %s: held task lock modes=%s total=%s", label, modes, elapsed)
		return elapsed
	}
	first := apply("first")
	before := snapshot()
	replay := apply("replay")
	if after := snapshot(); before != after {
		t.Fatal("constraint OID/definition changed on replay")
	}
	var retained int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid
 AND task_kind='single_copy' AND batch_id IS NULL AND state='queued' AND provider_get_attempts_reserved=0
 AND identity_recovery_state IS NULL AND settlement_reason IS NULL`, owner).Scan(&retained); err != nil || retained != rows {
		t.Fatalf("legacy tasks retained=%d want=%d err=%v", retained, rows, err)
	}
	t.Logf("0043 isolated DDL transaction: legacy_rows=%d first_apply=%s replay=%s (uncontended, not production downtime)", rows, first, replay)
}
