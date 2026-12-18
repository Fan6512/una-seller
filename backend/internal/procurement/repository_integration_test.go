package procurement

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed testdata/b1a_schema.sql
var isolatedSchemaSQL string

func TestPUR01B1ACredentialCipher(t *testing.T) {
	c, err := NewCredentialCipher(make([]byte, 32), "test-key")
	if err != nil {
		t.Fatal(err)
	}
	a, err := c.Seal("owner", "account", "synthetic-secret")
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Seal("owner", "account", "synthetic-secret")
	if err != nil || bytes.Equal(a, b) || bytes.Contains(a, []byte("synthetic-secret")) {
		t.Fatal("credentials were not randomized and protected")
	}
	if got, err := c.Open("owner", "account", a); err != nil || got != "synthetic-secret" {
		t.Fatal("credential round trip failed")
	}
	for _, scope := range [][2]string{{"other", "account"}, {"owner", "other"}} {
		if _, err := c.Open(scope[0], scope[1], a); err == nil {
			t.Fatal("credential accepted in wrong scope")
		}
	}
	a[len(a)-1] ^= 1
	if _, err := c.Open("owner", "account", a); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
}

func TestPUR01B1APostgresFourTableContract(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL 17")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") || (cfg.ConnConfig.Host != "127.0.0.1" && cfg.ConnConfig.Host != "localhost") {
		t.Fatal("requires loopback disposable _test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	name := fmt.Sprintf("pur_b1a_%d_test", time.Now().UnixNano())
	ident := pgx.Identifier{name}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+ident); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP DATABASE "+ident); err != nil {
			t.Error(err)
		}
	}()
	cfg.ConnConfig.Database = name
	cfg.MaxConns = 2
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	expect := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	var version int
	must(db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version))
	if version/10000 != 17 {
		t.Fatalf("expected PostgreSQL 17, got %d", version)
	}
	must(migrations.Apply(ctx, db))
	must(migrations.Apply(ctx, db))
	var absent bool
	must(db.QueryRow(ctx, "SELECT to_regclass('app.procurement_accounts') IS NULL AND to_regclass('app.procurement_warehouses') IS NULL AND to_regclass('app.warehouse_sku_mapping') IS NULL AND to_regclass('app.warehouse_stock_cache') IS NULL").Scan(&absent))
	if !absent {
		t.Fatal("production migration registry unexpectedly creates B1A tables")
	}
	// Only this disposable database receives the unnumbered candidate DDL.
	conn, err := db.Acquire(ctx)
	must(err)
	_, err = conn.Conn().PgConn().Exec(ctx, isolatedSchemaSQL).ReadAll()
	conn.Release()
	must(err)
	conn, err = db.Acquire(ctx)
	must(err)
	_, err = conn.Conn().PgConn().Exec(ctx, isolatedSchemaSQL).ReadAll()
	conn.Release()
	must(err)
	cipher, err := NewCredentialCipher(make([]byte, 32), "test-key")
	must(err)
	repo, err := NewRepository(db, cipher)
	must(err)
	var owner, other, storeID string
	must(db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&owner))
	must(db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&other))
	const seller, child = "9000000000000000001", "9000000000000000002"
	const markets = `[{"user_id":9000000000000000002,"site_id":"MLM","logistic_type":"remote"}]`
	must(db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
VALUES($1::uuid,$2,'connected',$3,$3,clock_timestamp()+interval '1 hour',$4::jsonb,'verified') RETURNING id::text`, owner, seller, []byte("synthetic-token"), markets).Scan(&storeID))
	const origin = "https://jiahong.huoxiaoyi.com/api/open/developer_platform"
	account, err := repo.CreatePendingAccount(ctx, owner, "Synthetic HXY", origin)
	must(err)
	second, err := repo.CreatePendingAccount(ctx, other, "Other HXY", origin)
	must(err)
	active, err := repo.ActivateAccount(ctx, owner, account.ID, 1, "tenant-test", seller, "synthetic-secret")
	must(err)
	if active.AuthRevision != 2 || active.Status != "active" {
		t.Fatal("activation not persisted")
	}
	_, err = repo.GetAccount(ctx, other, account.ID)
	expect(err, ErrNotFound)
	_, err = repo.ActivateAccount(ctx, other, second.ID, 1, "tenant-test", seller, "other-secret")
	expect(err, ErrConflict)
	var blob []byte
	must(db.QueryRow(ctx, "SELECT encrypted_credentials FROM app.procurement_accounts WHERE id=$1::uuid", account.ID).Scan(&blob))
	if got, err := cipher.Open(owner, account.ID, blob); err != nil || got != "synthetic-secret" {
		t.Fatal("stored ciphertext does not authenticate")
	}
	_, err = repo.ActivateAccount(ctx, owner, account.ID, 1, "tenant-test", seller, "stale-secret")
	expect(err, ErrConflict)
	must(repo.UpsertWarehouses(ctx, owner, account.ID, active.AuthRevision, []Warehouse{{ID: "0007"}}))
	in := MappingInput{AccountID: account.ID, StoreID: storeID, ParentSellerID: seller, SiteID: "MLM", LogisticType: "remote", ChildSellerID: child, ItemID: "MLM123", VariantKey: "variation:98765", GoodsID: "goods-1", GoodsSKUID: "sku-1", EvidenceVerified: true}
	mappingID, err := repo.ConfirmMapping(ctx, owner, owner, in)
	must(err)
	wrong := in
	wrong.ChildSellerID = "not-authorized"
	_, err = repo.ConfirmMapping(ctx, owner, owner, wrong)
	expect(err, ErrConflict)
	_, err = repo.ConfirmMapping(ctx, owner, other, in)
	expect(err, ErrInvalid)
	_, err = repo.ConfirmMapping(ctx, owner, owner, in)
	expect(err, ErrConflict)
	in.ExpectedRevision = 1
	in.GoodsSKUID = "sku-2"
	replacement, err := repo.ConfirmMapping(ctx, owner, owner, in)
	must(err)
	var rev int64
	must(db.QueryRow(ctx, "SELECT revision FROM app.warehouse_sku_mapping WHERE id=$1::uuid AND status='confirmed'", replacement).Scan(&rev))
	if rev != 2 || mappingID == replacement {
		t.Fatal("mapping version did not advance")
	}
	_, err = repo.ConfirmMapping(ctx, owner, owner, in)
	expect(err, ErrConflict)
	if _, err = db.Exec(ctx, "UPDATE app.warehouse_sku_mapping SET unit_cost_cny=1.005 WHERE id=$1::uuid", replacement); err == nil {
		t.Fatal("database rounded excessive monetary precision")
	}
	lease1, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	_, err = repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	expect(err, ErrConflict)
	_, err = db.Exec(ctx, "UPDATE app.procurement_accounts SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1::uuid", account.ID)
	must(err)
	lease2, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	if lease2.Epoch <= lease1.Epoch {
		t.Fatal("lease epoch did not advance")
	}
	zero, locked, onWay := int64(0), int64(3), int64(5)
	row := StockRow{GoodsSKUID: "sku-1", GoodsID: "goods-1", Available: &zero, Locked: &locked, OnWay: &onWay}
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease1, 1, []StockRow{row}, true), ErrConflict)
	must(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease2, 1, []StockRow{row}, true))
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease2, 1, []StockRow{row}, true), ErrConflict)
	got, err := repo.ListStock(ctx, owner, account.ID, "sku-1", 5*time.Minute)
	must(err)
	if len(got) != 1 || !got[0].UsableNow || got[0].Available == nil || *got[0].Available != 0 || got[0].WarehouseID != "0007" || got[0].Stock != nil {
		t.Fatalf("explicit zero and missing stock not distinguished: %#v", got)
	}
	got, err = repo.ListStock(ctx, other, account.ID, "sku-1", 5*time.Minute)
	must(err)
	if len(got) != 0 {
		t.Fatal("cross-owner stock exposed")
	}
	lease3, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	got, err = repo.ListStock(ctx, owner, account.ID, "sku-1", 5*time.Minute)
	must(err)
	if len(got) != 1 || got[0].UsableNow {
		t.Fatal("in-flight observation shown as current")
	}
	negative := int64(-1)
	bad := row
	bad.Available = &negative
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease3, 1, []StockRow{bad}, true), ErrInvalid)
	bad.Available = nil
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease3, 1, []StockRow{bad}, true), ErrInvalid)
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease3, 1, []StockRow{row, row}, true), ErrInvalid)
	must(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease3, 1, nil, false))
	got, err = repo.ListStock(ctx, owner, account.ID, "sku-1", 5*time.Minute)
	must(err)
	if len(got) != 1 || got[0].UsableNow || got[0].Available == nil || *got[0].Available != 0 {
		t.Fatal("partial observation erased previous fact or marked it current")
	}
	lease4, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	must(repo.DisconnectAccount(ctx, owner, account.ID, active.CredentialRevision))
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease4, 1, []StockRow{row}, true), ErrConflict)
	_, err = repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	expect(err, ErrConflict)
	_, err = repo.ActivateAccount(ctx, other, second.ID, 1, "tenant-test", seller, "other-secret")
	expect(err, ErrConflict)
	var cleared bool
	must(db.QueryRow(ctx, "SELECT encrypted_credentials IS NULL AND key_id IS NULL FROM app.procurement_accounts WHERE id=$1::uuid", account.ID).Scan(&cleared))
	if !cleared {
		t.Fatal("disconnect retained credentials")
	}
	var rlsCount int
	must(db.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
WHERE n.nspname='app' AND c.relrowsecurity AND c.relname IN ('procurement_accounts','procurement_warehouses','warehouse_sku_mapping','warehouse_stock_cache')`).Scan(&rlsCount))
	if rlsCount != 4 {
		t.Fatalf("RLS enabled on %d of 4 tables", rlsCount)
	}
}
