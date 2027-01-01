package migrations

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProcurementGenerationUpgrade0072AndReplayPG17(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL 17")
	}
	cfg, e := pgxpool.ParseConfig(dsn)
	if e != nil || !strings.HasSuffix(cfg.ConnConfig.Database, "_test") || (cfg.ConnConfig.Host != "127.0.0.1" && cfg.ConnConfig.Host != "localhost") {
		t.Fatal("requires loopback disposable _test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, e := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if e != nil {
		t.Fatal(e)
	}
	defer admin.Close(context.Background())
	var version int
	if e = admin.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); e != nil || version/10000 != 17 {
		t.Fatalf("requires PG17 %d %v", version, e)
	}
	name := pgx.Identifier{fmt.Sprintf("pur_generation_%d_test", time.Now().UnixNano())}.Sanitize()
	if _, e = admin.Exec(ctx, "CREATE DATABASE "+name); e != nil {
		t.Fatal(e)
	}
	defer func() {
		done, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, e := admin.Exec(done, "DROP DATABASE "+name); e != nil {
			t.Error(e)
		}
	}()
	cfg.ConnConfig.Database = strings.Trim(name, "\"")
	db, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	// Replay the exact historical embedded SQL in CI's apply_through order.
	// No manual drop of a new column is substituted for an actual old schema.
	registry, e := os.ReadFile("migrations.go")
	must(e)
	embedded := regexp.MustCompile(`(?m)^//go:embed (\d{4}_[^\r\n]+\.sql)\r?$`).FindAllSubmatch(registry, -1)
	c, e := db.Acquire(ctx)
	must(e)
	defer c.Release()
	last := ""
	for _, entry := range embedded {
		n := string(entry[1])
		v, e := strconv.Atoi(n[:4])
		must(e)
		if v > 72 {
			break
		}
		raw, e := os.ReadFile(n)
		must(e)
		_, e = c.Conn().PgConn().Exec(ctx, string(raw)).ReadAll()
		must(e)
		last = n
	}
	c.Release()
	if last != "0072_publication_batch_seals.sql" {
		t.Fatalf("incorrect predecessor %s", last)
	}
	var prior bool
	must(db.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM information_schema.columns WHERE table_schema='app' AND table_name='meli_store_connections' AND column_name='procurement_generation')`).Scan(&prior))
	if !prior {
		t.Fatal("old schema unexpectedly has generation")
	}
	var owner, live, archived string
	must(db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&owner))
	must(db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,nickname,status,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status,publication_rules,publication_rules_revision,read_only_protection)
 VALUES($1,'71001','Synthetic live','connected','\x0001','\x0002',clock_timestamp()+interval '1 day','[{"user_id":71011,"site_id":"MLB","logistic_type":"remote"}]','verified','{"fixture":true}',7,true) RETURNING id::text`, owner).Scan(&live))
	must(db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(id,owner_user_id,seller_id,status,archived_seller_id,last_unbound_at,unbound_at,operations_enabled,messages_enabled,read_only_protection,publication_enabled)
 SELECT id,$1,'archive:'||id::text,'disconnected','72001',now(),now(),false,false,true,false FROM (SELECT gen_random_uuid() AS id)x RETURNING id::text`, owner).Scan(&archived))
	before := map[string]map[string]any{}
	readRow := func(id string) map[string]any {
		t.Helper()
		var raw []byte
		must(db.QueryRow(ctx, `SELECT to_jsonb(s) FROM app.meli_store_connections s WHERE id=$1`, id).Scan(&raw))
		var v map[string]any
		must(json.Unmarshal(raw, &v))
		return v
	}
	for _, id := range []string{live, archived} {
		before[id] = readRow(id)
	}
	must(Apply(ctx, db))
	// Every actual old column remains equal, and new values are born once.
	generation := map[string]string{}
	for _, id := range []string{live, archived} {
		row := readRow(id)
		g, ok := row["procurement_generation"].(string)
		if !ok || g == "" || g == "00000000-0000-0000-0000-000000000000" {
			t.Fatal("missing migrated generation")
		}
		generation[id] = g
		delete(row, "procurement_generation")
		if !reflect.DeepEqual(row, before[id]) {
			t.Fatal("0073 changed historical store facts")
		}
	}
	if generation[live] == generation[archived] {
		t.Fatal("legacy stores share epoch")
	}
	must(Apply(ctx, db))
	must(Apply(ctx, db))
	for _, id := range []string{live, archived} {
		if readRow(id)["procurement_generation"] != generation[id] {
			t.Fatal("migration replay invalidated existing epoch")
		}
	}
	var correct bool
	must(db.QueryRow(ctx, `SELECT (SELECT count(*)=1 AND bool_and(tgenabled='O') FROM pg_trigger WHERE tgrelid='app.meli_store_connections'::regclass AND tgname='rotate_procurement_generation' AND tgfoid=to_regprocedure('app.rotate_procurement_generation()'))
 AND (SELECT relrowsecurity FROM pg_class WHERE oid='app.meli_store_connections'::regclass)
 AND NOT EXISTS(SELECT FROM pg_class c CROSS JOIN LATERAL aclexplode(COALESCE(c.relacl,acldefault('r',c.relowner))) a WHERE c.oid='app.meli_store_connections'::regclass AND a.grantee=0)
 AND to_regclass('app.procurement_accounts') IS NULL AND to_regclass('app.procurement_hxy_shop_bindings') IS NULL
 AND to_regclass('app.procurement_hxy_order_read_approvals') IS NULL`).Scan(&correct))
	if !correct {
		t.Fatal("unexpected trigger, permissions or procurement production schema")
	}
}
