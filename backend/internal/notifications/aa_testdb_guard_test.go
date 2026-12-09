package notifications

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func randomTestDatabaseBase(t *testing.T, prefix string) string {
	t.Helper()
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal(err)
	}
	return prefix + "_" + hex.EncodeToString(raw[:]) + "_test"
}

func randomHex(t *testing.T) string {
	t.Helper()
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(raw[:])
}

func dropTestDatabase(t *testing.T, admin *pgx.Conn, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := admin.Exec(ctx, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Errorf("cleanup isolated database %q: %v", name, err)
	}
}

// The notifications pool must open the derived database, not the database named
// by TEST_DATABASE_URL, and initialising it must leave the original untouched.
func TestNotificationsPoolUsesDerivedDatabase(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated TEST_DATABASE_URL")
	}
	if os.Getenv("TEST_RESTART_PHASE") == "down" {
		t.Skip("PostgreSQL is stopped during the down phase")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planIsolatedDatabase(cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	original, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close(context.Background())
	tableName := "original_sentinel_" + randomHex(t)
	table := pgx.Identifier{tableName}.Sanitize()
	if _, err = original.Exec(ctx, "CREATE TABLE public."+table+"(value text)"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if _, err := original.Exec(cleanup, "DROP TABLE public."+table); err != nil {
			t.Errorf("cleanup original sentinel table: %v", err)
		}
	}()
	if _, err = original.Exec(ctx, "INSERT INTO public."+table+" VALUES('original-keep')"); err != nil {
		t.Fatal(err)
	}

	_, p := testDatabase(t)
	var isolated, originalName string
	if err = p.DB.QueryRow(ctx, "SELECT current_database()").Scan(&isolated); err != nil {
		t.Fatal(err)
	}
	if err = original.QueryRow(ctx, "SELECT current_database()").Scan(&originalName); err != nil {
		t.Fatal(err)
	}
	if isolated != plan.name {
		t.Fatalf("notifications pool connected to %q, want derived %q", isolated, plan.name)
	}
	if isolated == originalName {
		t.Fatalf("notifications pool reused the original database %q", originalName)
	}
	var leaked bool
	if err = p.DB.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", "public."+tableName).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked {
		t.Fatalf("original table %q is visible from the isolated database", tableName)
	}
	var value string
	if err = original.QueryRow(ctx, "SELECT value FROM public."+table).Scan(&value); err != nil || value != "original-keep" {
		t.Fatalf("original database changed during initialisation: value=%q err=%v", value, err)
	}
	t.Logf("notifications pool database=%s original=%s", isolated, originalName)
}

func TestPlanIsolatedDatabase(t *testing.T) {
	// The suffix is 14 bytes, so 49 base bytes derive exactly 63 bytes.
	fitBase := strings.Repeat("a", 44) + "_test"
	overBase := strings.Repeat("a", 45) + "_test"
	cases := []struct {
		name        string
		host        string
		database    string
		phase       string
		fallback    string
		wantName    string
		wantCreate  bool
		wantConnect bool
		wantErr     bool
	}{
		{name: "ci database", host: "127.0.0.1", database: "una_seller_test",
			wantName: "una_seller_test_notifications", wantCreate: true, wantConnect: true},
		{name: "local isolated", host: "localhost", database: "una_seller_local_test",
			wantName: "una_seller_local_test_notifications", wantCreate: true, wantConnect: true},
		{name: "unix socket", database: "una_seller_test",
			wantName: "una_seller_test_notifications", wantCreate: true, wantConnect: true},
		{name: "ipv6 loopback", host: "::1", database: "una_seller_test",
			wantName: "una_seller_test_notifications", wantCreate: true, wantConnect: true},
		{name: "restart before recreates", host: "127.0.0.1", database: "una_seller_test", phase: "before",
			wantName: "una_seller_test_notifications", wantCreate: true, wantConnect: true},
		{name: "restart down offline", host: "127.0.0.1", database: "una_seller_test", phase: "down",
			wantName: "una_seller_test_notifications"},
		{name: "restart after reuses", host: "127.0.0.1", database: "una_seller_test", phase: "after",
			wantName: "una_seller_test_notifications", wantConnect: true},
		{name: "empty database", host: "127.0.0.1", wantErr: true},
		{name: "maintenance postgres", host: "127.0.0.1", database: "postgres", wantErr: true},
		{name: "maintenance template0", host: "127.0.0.1", database: "template0", wantErr: true},
		{name: "maintenance template1", host: "127.0.0.1", database: "template1", wantErr: true},
		{name: "production name", host: "127.0.0.1", database: "una_seller", wantErr: true},
		{name: "production marker", host: "127.0.0.1", database: "una_seller_prod", wantErr: true},
		{name: "already derived", host: "127.0.0.1", database: "una_seller_test_notifications", wantErr: true},
		{name: "derived name fits 63 bytes", host: "127.0.0.1", database: fitBase,
			wantName: fitBase + "_notifications", wantCreate: true, wantConnect: true},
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
			if plan.recreate != tc.wantCreate || plan.connect != tc.wantConnect {
				t.Fatalf("plan = %+v, want recreate=%v connect=%v", plan, tc.wantCreate, tc.wantConnect)
			}
			if len(plan.name) > isolatedDatabaseMaxLen {
				t.Fatalf("derived name %q exceeds the PostgreSQL identifier limit", plan.name)
			}
		})
	}
}

// A database this harness does not own must never be dropped or reused.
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
	if _, err = planIsolatedDatabase(cfg, ""); err != nil {
		t.Fatal(err)
	}
	adminCfg := cfg.Copy()
	adminCfg.Database = "postgres"
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())

	foreignCfg := cfg.Copy()
	foreignCfg.Database = randomTestDatabaseBase(t, "una_seller_guard")
	foreignPlan, err := planIsolatedDatabase(foreignCfg, "")
	if err != nil {
		t.Fatal(err)
	}
	foreignName := pgx.Identifier{foreignPlan.name}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+foreignName); err != nil {
		t.Fatal(err)
	}
	cleanupForeign := func() {
		dropTestDatabase(t, admin, foreignPlan.name)
	}
	defer cleanupForeign()

	sentinelCfg := adminCfg.Copy()
	sentinelCfg.Database = foreignPlan.name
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

	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, foreignPlan); err == nil {
		t.Fatal("prepare dropped a database without an ownership marker")
	}
	reuse := foreignPlan
	reuse.recreate = false
	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, reuse); err == nil {
		t.Fatal("after phase reused a database without an ownership marker")
	}
	verify, err := pgx.ConnectConfig(ctx, sentinelCfg)
	if err != nil {
		t.Fatalf("sentinel database disappeared: %v", err)
	}
	var value string
	if err = verify.QueryRow(ctx, "SELECT value FROM public.guard_sentinel").Scan(&value); err != nil {
		verify.Close(ctx)
		t.Fatalf("sentinel data lost: %v", err)
	}
	verify.Close(ctx)
	if value != "keep-me" {
		t.Fatalf("sentinel value = %q", value)
	}

	foreign := isolatedDatabasePlan{base: cfg.Database, name: cfg.Database + "_notifications_sentinel", recreate: true}
	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, foreign); err == nil {
		t.Fatal("prepare accepted a database name it did not derive")
	}

	// A database this harness created and marked is recreated and reused.
	okCfg := cfg.Copy()
	okCfg.Database = randomTestDatabaseBase(t, "una_seller_guard_ok")
	okPlan, err := planIsolatedDatabase(okCfg, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, okPlan); err != nil {
		t.Fatalf("owned database was rejected: %v", err)
	}
	defer dropTestDatabase(t, admin, okPlan.name)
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
	reuseOK := okPlan
	reuseOK.recreate = false
	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, reuseOK); err != nil {
		t.Fatalf("restart reuse rejected its own database: %v", err)
	}
	if err = probe.QueryRow(ctx, "SELECT value FROM public.guard_probe").Scan(&value); err != nil || value != "persist" {
		probe.Close(ctx)
		t.Fatalf("restart reuse lost fixtures: value=%q err=%v", value, err)
	}
	probe.Close(ctx)
}

// A second test process must wait for the database lock instead of dropping or
// rewriting a database that the first process still owns.
func TestIsolatedDatabasePrepWaitsForConcurrentOwner(t *testing.T) {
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
	if _, err = planIsolatedDatabase(cfg, ""); err != nil {
		t.Fatal(err)
	}
	adminCfg := cfg.Copy()
	adminCfg.Database = "postgres"
	lockCfg := cfg.Copy()
	lockCfg.Database = randomTestDatabaseBase(t, "una_seller_guard_lock")
	plan, err := planIsolatedDatabase(lockCfg, "")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	// The owner creates, marks and locks the database for the rest of the test.
	if err = prepareIsolatedDatabase(ctx, admin, adminCfg, plan); err != nil {
		t.Fatal(err)
	}
	defer dropTestDatabase(t, admin, plan.name)
	targetCfg := adminCfg.Copy()
	targetCfg.Database = plan.name
	target, err := pgx.ConnectConfig(ctx, targetCfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = target.Exec(ctx, "CREATE TABLE public.owner_sentinel(value text)"); err != nil {
		t.Fatal(err)
	}
	if _, err = target.Exec(ctx, "INSERT INTO public.owner_sentinel VALUES('owner-keep')"); err != nil {
		t.Fatal(err)
	}

	blocked, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	wait, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	err = prepareIsolatedDatabase(wait, blocked, adminCfg, plan)
	stop()
	blocked.Close(context.Background())
	if err == nil {
		t.Fatal("concurrent recreate did not wait for the database owner")
	}
	blockedReuse, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	reuse := plan
	reuse.recreate = false
	waitReuse, stopReuse := context.WithTimeout(ctx, 500*time.Millisecond)
	err = prepareIsolatedDatabase(waitReuse, blockedReuse, adminCfg, reuse)
	stopReuse()
	blockedReuse.Close(context.Background())
	if err == nil {
		t.Fatal("concurrent reuse did not wait for the database owner")
	}

	var value string
	if err = target.QueryRow(ctx, "SELECT value FROM public.owner_sentinel").Scan(&value); err != nil || value != "owner-keep" {
		target.Close(ctx)
		t.Fatalf("owner data changed: value=%q err=%v", value, err)
	}
	var markers int
	if err = target.QueryRow(ctx, "SELECT count(*) FROM "+isolatedDatabaseOwner+" WHERE owner=$1",
		plan.base).Scan(&markers); err != nil || markers != 1 {
		target.Close(ctx)
		t.Fatalf("ownership marker changed: count=%d err=%v", markers, err)
	}
	var exists bool
	if err = admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname=$1)",
		plan.name).Scan(&exists); err != nil || !exists {
		target.Close(ctx)
		t.Fatalf("owner database missing: exists=%v err=%v", exists, err)
	}
	target.Close(ctx)
}
