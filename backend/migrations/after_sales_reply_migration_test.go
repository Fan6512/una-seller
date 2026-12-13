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

// Exact 0045 shape from 6564cc69 before receipt recovery was added.
const historicalAfterSalesRepliesSQL = `
-- Reserve before sending. A crash or ambiguous result blocks further writes
-- to the same conversation until independently reconciled. No customer text.
CREATE TABLE IF NOT EXISTS app.after_sales_replies (
    store_id uuid NOT NULL REFERENCES app.meli_store_connections(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    site_id text NOT NULL,
    seller_id text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('question','message','claim')),
    conversation_id text NOT NULL,
    revision text NOT NULL,
    state text NOT NULL DEFAULT 'unknown' CHECK (state IN ('unknown','accepted','rejected')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(store_id,site_id,seller_id,kind,conversation_id,revision)
);
CREATE UNIQUE INDEX IF NOT EXISTS after_sales_one_pending_reply
    ON app.after_sales_replies(store_id,site_id,seller_id,kind,conversation_id)
    WHERE state='unknown';
ALTER TABLE app.after_sales_replies ENABLE ROW LEVEL SECURITY;

-- Each explicit retry names the last confirmed rejection it is resolving.
ALTER TABLE app.after_sales_replies ADD COLUMN IF NOT EXISTS attempt bigint NOT NULL DEFAULT 1;
ALTER TABLE app.after_sales_replies ADD COLUMN IF NOT EXISTS retry_at timestamptz;
`

func TestAfterSalesRepliesPopulatedLegacyUpgradePostgres(t *testing.T) {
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
	name := fmt.Sprintf("after_sales_0045_%d_test", time.Now().UnixNano())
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
	if _, err := db.Exec(ctx, `WITH owner AS (
 INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id
), store AS (
 INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status)
 SELECT id,'1234','disconnected' FROM owner RETURNING id,owner_user_id
)
INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state,attempt,retry_at)
SELECT store.id,store.owner_user_id,'MLB','987654','question',v.id,v.id,v.state,2,now()
FROM store CROSS JOIN (VALUES ('1','unknown'),('2','rejected'),('3','accepted')) v(id,state)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := Apply(ctx, db); err != nil {
			t.Fatalf("migration pass %d: %v", i+1, err)
		}
		var summary string
		if err := db.QueryRow(ctx, `SELECT string_agg(conversation_id||':'||state||':'||attempt::text,',' ORDER BY conversation_id)
FROM app.after_sales_replies WHERE content_hash IS NULL AND source_hash IS NULL`).Scan(&summary); err != nil || summary != "1:unknown:2,2:unknown:2,3:accepted:2" {
			t.Fatalf("migration pass %d lost or changed legacy evidence: %q, %v", i+1, summary, err)
		}
	}
	var pendingBlocked bool
	if err := db.QueryRow(ctx, `WITH try_insert AS (
 INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state)
 SELECT store_id,owner_user_id,site_id,seller_id,kind,conversation_id,'new-version','reserved'
 FROM app.after_sales_replies WHERE conversation_id='2'
 ON CONFLICT DO NOTHING RETURNING true
)
SELECT NOT EXISTS(SELECT FROM try_insert)`).Scan(&pendingBlocked); err != nil || !pendingBlocked {
		t.Fatalf("legacy unknown did not block a new reservation: %v, %v", pendingBlocked, err)
	}
}
