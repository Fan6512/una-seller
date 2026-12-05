package notifications

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPlanIsolatedDatabase(t *testing.T) {
	// The suffix is 14 bytes, so 49 base bytes derive exactly 63 bytes.
	fitBase := strings.Repeat("a", 44) + "_test"
	overBase := strings.Repeat("a", 45) + "_test"
	cases := []struct {
		name       string
		host       string
		database   string
		phase      string
		fallback   string
		wantName   string
		wantCreate bool
		wantErr    bool
	}{
		{name: "ci database", host: "127.0.0.1", database: "una_seller_test",
			wantName: "una_seller_test_notifications", wantCreate: true},
		{name: "local isolated", host: "localhost", database: "una_seller_local_test",
			wantName: "una_seller_local_test_notifications", wantCreate: true},
		{name: "unix socket", database: "una_seller_test",
			wantName: "una_seller_test_notifications", wantCreate: true},
		{name: "ipv6 loopback", host: "::1", database: "una_seller_test",
			wantName: "una_seller_test_notifications", wantCreate: true},
		{name: "restart before recreates", host: "127.0.0.1", database: "una_seller_test", phase: "before",
			wantName: "una_seller_test_notifications", wantCreate: true},
		{name: "restart down reuses", host: "127.0.0.1", database: "una_seller_test", phase: "down",
			wantName: "una_seller_test_notifications"},
		{name: "restart after reuses", host: "127.0.0.1", database: "una_seller_test", phase: "after",
			wantName: "una_seller_test_notifications"},
		{name: "empty database", host: "127.0.0.1", wantErr: true},
		{name: "maintenance postgres", host: "127.0.0.1", database: "postgres", wantErr: true},
		{name: "maintenance template0", host: "127.0.0.1", database: "template0", wantErr: true},
		{name: "maintenance template1", host: "127.0.0.1", database: "template1", wantErr: true},
		{name: "production name", host: "127.0.0.1", database: "una_seller", wantErr: true},
		{name: "production marker", host: "127.0.0.1", database: "una_seller_prod", wantErr: true},
		{name: "already derived", host: "127.0.0.1", database: "una_seller_test_notifications", wantErr: true},
		{name: "derived name fits 63 bytes", host: "127.0.0.1", database: fitBase,
			wantName: fitBase + "_notifications", wantCreate: true},
		{name: "derived name exceeds 63 bytes", host: "127.0.0.1", database: overBase, wantErr: true},
		{name: "dash", host: "127.0.0.1", database: "una-seller-test", wantErr: true},
		{name: "uppercase", host: "127.0.0.1", database: "Una_seller_test", wantErr: true},
		{name: "space", host: "127.0.0.1", database: "una seller_test", wantErr: true},
		{name: "sql injection", host: "127.0.0.1", database: `una_seller_test";DROP DATABASE x;--`, wantErr: true},
		{name: "remote address", host: "10.1.2.3", database: "una_seller_test", wantErr: true},
		{name: "remote hostname", host: "db.example.com", database: "una_seller_test", wantErr: true},
		{name: "wildcard address", host: "0.0.0.0", database: "una_seller_test", wantErr: true},
		{name: "remote fallback", host: "127.0.0.1", database: "una_seller_test",
			fallback: "10.1.2.3", wantErr: true},
		{name: "invalid phase", host: "127.0.0.1", database: "una_seller_test", phase: "later", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &pgx.ConnConfig{}
			cfg.Host = tc.host
			cfg.Database = tc.database
			if tc.fallback != "" {
				cfg.Fallbacks = []*pgconn.FallbackConfig{{Host: tc.fallback}}
			}
			plan, err := planIsolatedDatabase(cfg, tc.phase)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected rejection, got plan %+v", plan)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if plan.name != tc.wantName || plan.base != tc.database {
				t.Fatalf("plan = %+v, want name %q for %q", plan, tc.wantName, tc.database)
			}
			if plan.recreate != tc.wantCreate {
				t.Fatalf("recreate = %v, want %v", plan.recreate, tc.wantCreate)
			}
			if len(plan.name) > isolatedDatabaseMaxLen {
				t.Fatalf("derived name %q exceeds the PostgreSQL identifier limit", plan.name)
			}
		})
	}
}

// A database this harness does not own must never be dropped, even when the
// caller hands prepareIsolatedDatabase an existing database with live data.
func TestIsolatedDatabaseGuardKeepsSentinelData(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	adminCfg := cfg.Copy()
	adminCfg.Database = "postgres"
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())

	guardCfg := cfg.Copy()
	guardCfg.Database = cfg.Database + "_guard_test"
	guardPlan, err := planIsolatedDatabase(guardCfg, "")
	if err != nil {
		t.Fatal(err)
	}
	quoted := pgx.Identifier{guardPlan.name}.Sanitize()
	dropGuard := func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		_, _ = admin.Exec(cleanup, "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)")
	}
	dropGuard()
	defer dropGuard()
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	sentinelCfg := adminCfg.Copy()
	sentinelCfg.Database = guardPlan.name
	sentinel, err := pgx.ConnectConfig(ctx, sentinelCfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"CREATE TABLE public.guard_sentinel(value text)",
		"INSERT INTO public.guard_sentinel VALUES('keep-me')",
	} {
		if _, err = sentinel.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	sentinel.Close(ctx)

	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, guardPlan); err == nil {
		t.Fatal("prepare dropped a database without an ownership marker")
	}
	var value string
	verify, err := pgx.ConnectConfig(ctx, sentinelCfg)
	if err != nil {
		t.Fatalf("sentinel database disappeared: %v", err)
	}
	defer verify.Close(ctx)
	if err = verify.QueryRow(ctx, "SELECT value FROM public.guard_sentinel").Scan(&value); err != nil {
		t.Fatalf("sentinel data lost: %v", err)
	}
	if value != "keep-me" {
		t.Fatalf("sentinel value = %q", value)
	}

	foreign := isolatedDatabasePlan{base: cfg.Database, name: cfg.Database + "_notifications_sentinel", recreate: true}
	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, foreign); err == nil {
		t.Fatal("prepare accepted a database name it did not derive")
	}

	// A database that this harness created and marked is recreated normally.
	okCfg := cfg.Copy()
	okCfg.Database = cfg.Database + "_guard_ok_test"
	okPlan, err := planIsolatedDatabase(okCfg, "")
	if err != nil {
		t.Fatal(err)
	}
	okQuoted := pgx.Identifier{okPlan.name}.Sanitize()
	dropOK := func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		_, _ = admin.Exec(cleanup, "DROP DATABASE IF EXISTS "+okQuoted+" WITH (FORCE)")
	}
	dropOK()
	defer dropOK()
	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, okPlan); err != nil {
		t.Fatalf("owned database was rejected: %v", err)
	}
	probeCfg := adminCfg.Copy()
	probeCfg.Database = okPlan.name
	probe, err := pgx.ConnectConfig(ctx, probeCfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = probe.Exec(ctx, "CREATE TABLE public.guard_probe(value text)"); err != nil {
		t.Fatal(err)
	}
	if _, err = probe.Exec(ctx, "INSERT INTO public.guard_probe VALUES('persist')"); err != nil {
		t.Fatal(err)
	}
	probe.Close(ctx)

	reuse := okPlan
	reuse.recreate = false
	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, reuse); err != nil {
		t.Fatalf("restart reuse dropped the owned database: %v", err)
	}
	reuseConn, err := pgx.ConnectConfig(ctx, probeCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reuseConn.Close(ctx)
	if err = reuseConn.QueryRow(ctx, "SELECT value FROM public.guard_probe").Scan(&value); err != nil || value != "persist" {
		t.Fatalf("restart reuse lost fixtures: value=%q err=%v", value, err)
	}
}

// A second test process must wait for the database lock, not drop the
// database a running suite is still using.
func TestIsolatedDatabasePrepWaitsForConcurrentOwner(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	adminCfg := cfg.Copy()
	adminCfg.Database = "postgres"
	lockCfg := cfg.Copy()
	lockCfg.Database = cfg.Database + "_guard_lock_test"
	plan, err := planIsolatedDatabase(lockCfg, "")
	if err != nil {
		t.Fatal(err)
	}
	quoted := pgx.Identifier{plan.name}.Sanitize()
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	if _, err = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		_, _ = admin.Exec(cleanup, "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)")
	}()

	holder, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = holder.Exec(ctx, "SELECT pg_advisory_lock(hashtext($1),hashtext($2))",
		isolatedDatabaseLock, plan.name); err != nil {
		t.Fatal(err)
	}

	blocked, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer blocked.Close(context.Background())
	wait, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	err = prepareIsolatedDatabase(wait, blocked, adminCfg, plan)
	stop()
	if err == nil {
		t.Fatal("prepare did not wait for the concurrent test process")
	}
	holder.Close(context.Background())

	check, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close(context.Background())
	var exists bool
	if err = check.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname=$1)",
		plan.name).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatalf("blocked prepare still created database %q", plan.name)
	}
}
