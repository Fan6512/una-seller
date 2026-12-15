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

func TestMeliClaimActionsMigrationIsIdempotentAndFencesActiveClaimsPostgres(t *testing.T) {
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
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	name := fmt.Sprintf("meli_claim_actions_%d_test", time.Now().UnixNano())
	sqlName := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+sqlName); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP DATABASE "+sqlName); err != nil {
			t.Error(err)
		}
	}()
	cfg.ConnConfig.Database = name
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{initialSQL, meliOauthSQL, historicalAfterSalesRepliesSQL} {
		if _, err = conn.Conn().PgConn().Exec(ctx, sql).ReadAll(); err != nil {
			conn.Release()
			t.Fatal(err)
		}
	}
	conn.Release()

	var owner, store string
	if err := db.QueryRow(ctx, `WITH owner AS (
 INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id
), store AS (
 INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status)
 SELECT id,'123456','disconnected' FROM owner RETURNING id,owner_user_id
)
SELECT owner_user_id::text,id::text FROM store`).Scan(&owner, &store); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := Apply(ctx, db); err != nil {
			t.Fatalf("migration pass %d: %v", i+1, err)
		}
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_actions
(store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state)
VALUES($1,$2,'MLM','123456','7001',gen_random_uuid(),'open_dispute','unknown')`, store, owner); err != nil {
		t.Fatal(err)
	}
	var blocked bool
	if err := db.QueryRow(ctx, `WITH attempt AS (
 INSERT INTO app.meli_claim_actions
 (store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state)
 VALUES($1,$2,'MLM','123456','7001',gen_random_uuid(),'refund','reserved')
 ON CONFLICT DO NOTHING RETURNING true
)
SELECT NOT EXISTS(SELECT FROM attempt)`, store, owner).Scan(&blocked); err != nil || !blocked {
		t.Fatalf("second active action was not fenced: blocked=%v err=%v", blocked, err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_actions
(store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state,
 percentage,amount,currency_id)
VALUES($1,$2,'MLM','123456','7002',gen_random_uuid(),'partial_refund','submitted',50.125,10.10125,'USD')`, store, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_actions
(store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state)
VALUES($1,$2,'MLM','123456','7004',gen_random_uuid(),'open_dispute','accepted')`, store, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_actions
(store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state)
VALUES($1,$2,'MLM','123456','7004',gen_random_uuid(),'refund','reserved')`, store, owner); err != nil {
		t.Fatalf("terminal mediation receipt should not fence a later allowed refund: %v", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_actions
(store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state,
 percentage,amount,currency_id)
VALUES($1,$2,'MLM','123456','7003',gen_random_uuid(),'partial_refund','submitted',100,20,'USD')`, store, owner); err == nil {
		t.Fatal("100% partial refund was accepted by schema")
	}
	var rls bool
	if err := db.QueryRow(ctx, `SELECT c.relrowsecurity FROM pg_class c
JOIN pg_namespace n ON n.oid=c.relnamespace
WHERE n.nspname='app' AND c.relname='meli_claim_actions'`).Scan(&rls); err != nil || !rls {
		t.Fatalf("claim action table RLS not enabled: %v %v", rls, err)
	}
	// Owner/store composite FK prevents mismatched receipts even for a privileged writer.
	var other string
	if err := db.QueryRow(ctx, `INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_actions
 (store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state)
 VALUES($1,$2,'MLM','123456','7009',gen_random_uuid(),'refund','reserved')`, store, other); err == nil {
		t.Fatal("mismatched owner/store receipt was accepted")
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_actions SET state='unknown',revision=revision+1 WHERE store_id=$1 AND claim_id='7004' AND state='accepted'`, store); err == nil {
		t.Fatal("database permitted terminal regression")
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_actions SET amount=11,revision=revision+1 WHERE store_id=$1 AND claim_id='7002'`, store); err == nil {
		t.Fatal("database permitted confirmed amount mutation")
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_actions
 (store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state,dispatched,dispatched_at)
 VALUES($1,$2,'MLM','123456','7010',gen_random_uuid(),'refund','verifying',true,clock_timestamp())`, store, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_claim_actions SET state='rejected',revision=revision+1 WHERE store_id=$1 AND claim_id='7010'`, store); err == nil {
		t.Fatal("database released a dispatched receipt before sender return")
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_claim_action_seals
 (store_id,owner_user_id,site_id,seller_id,claim_id,request_id)
 VALUES($1,$2,'MLM','123456','7011',gen_random_uuid())`, store, owner); err != nil {
		t.Fatal(err)
	}
	// Actual nonprivileged access, not just relrowsecurity metadata. The
	// disposable role and grants are rolled back with the transaction.
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	role := pgx.Identifier{fmt.Sprintf("claim_receipt_probe_%d", time.Now().UnixNano())}.Sanitize()
	for _, sql := range []string{"CREATE ROLE " + role + " NOLOGIN", "GRANT USAGE ON SCHEMA app TO " + role,
		"GRANT SELECT ON app.meli_claim_actions,app.meli_claim_action_seals TO " + role, "SET LOCAL ROLE " + role} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	var visible int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.meli_claim_actions`).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("nonprivileged role could read receipts: count=%d err=%v", visible, err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.meli_claim_action_seals`).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("nonprivileged role could read request seals: count=%d err=%v", visible, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_claim_actions`).Scan(&rows); err != nil || rows != 4 {
		t.Fatalf("unexpected durable receipt count %d: %v", rows, err)
	}
}
