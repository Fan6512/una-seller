package procurement

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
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
	const markets = `[{"user_id":9000000000000000002,"site_id":"MLM","logistic_type":"remote"},{"user_id":9000000000000000003,"site_id":"MLB","logistic_type":"remote"}]`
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
	// Two different owners attempt to bind a second identity at the same instant.
	firstRace, err := repo.CreatePendingAccount(ctx, owner, "Race one", origin)
	must(err)
	secondRace, err := repo.CreatePendingAccount(ctx, other, "Race two", origin)
	must(err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, a := range []Account{firstRace, secondRace} {
		go func(a Account) {
			<-start
			_, err := repo.ActivateAccount(ctx, a.OwnerUserID, a.ID, 1, "tenant-race", "same-customer", "synthetic-secret")
			results <- err
		}(a)
	}
	close(start)
	a, b := <-results, <-results
	if !((a == nil && errors.Is(b, ErrConflict)) || (b == nil && errors.Is(a, ErrConflict))) {
		t.Fatalf("concurrent account binding: %v / %v", a, b)
	}
	t.Log("A01 concurrent identity uniqueness and owner isolation PASS")
	var blob []byte
	must(db.QueryRow(ctx, "SELECT encrypted_credentials FROM app.procurement_accounts WHERE id=$1::uuid", account.ID).Scan(&blob))
	if got, err := cipher.Open(owner, account.ID, blob); err != nil || got != "synthetic-secret" {
		t.Fatal("stored ciphertext does not authenticate")
	}
	_, err = repo.ActivateAccount(ctx, owner, account.ID, 1, "tenant-test", seller, "stale-secret")
	expect(err, ErrConflict)
	directoryLease, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	must(repo.UpsertWarehouses(ctx, owner, account.ID, directoryLease, []Warehouse{{ID: "0007"}}))
	expect(repo.UpsertWarehouses(ctx, owner, account.ID, directoryLease, []Warehouse{{ID: "0007"}}), ErrConflict)
	in := MappingInput{AccountID: account.ID, StoreID: storeID, ParentSellerID: seller, SiteID: "MLM", LogisticType: "remote", ChildSellerID: child, ItemID: "MLM123", VariantKey: "variation:98765", GoodsID: "goods-1", GoodsSKUID: "sku-1", SpecSummary: "Black"}
	var generation string
	readGeneration := func() {
		must(db.QueryRow(ctx, "SELECT procurement_generation::text FROM app.meli_store_connections WHERE id=$1", storeID).Scan(&generation))
	}
	readGeneration()
	evidenceFor := func(in MappingInput) mappingEvidence {
		return mappingEvidence{sale: in, storeGeneration: generation, tenant: "tenant-test", customer: seller, authRevision: active.AuthRevision, goodsClass: 1, parentCount: 1, skuCount: 1, unitRatio: 1, stockGoodsID: in.GoodsID, stockSKUID: in.GoodsSKUID}
	}
	mappingID, err := repo.ConfirmMapping(ctx, owner, owner, in, evidenceFor(in))
	must(err)
	wrong := in
	wrong.ChildSellerID = "not-authorized"
	_, err = repo.ConfirmMapping(ctx, owner, owner, wrong, evidenceFor(wrong))
	expect(err, ErrConflict)
	_, err = repo.ConfirmMapping(ctx, owner, other, in, evidenceFor(in))
	expect(err, ErrInvalid)
	_, err = repo.ConfirmMapping(ctx, owner, owner, in, evidenceFor(in))
	expect(err, ErrConflict)
	in.ExpectedRevision = 1
	in.ExpectedMappingID = mappingID
	in.GoodsSKUID = "sku-2"
	replacement, err := repo.ConfirmMapping(ctx, owner, owner, in, evidenceFor(in))
	must(err)
	must(repo.ReadMappingReceipt(ctx, owner, account.ID, replacement))
	expect(repo.ReadMappingReceipt(ctx, other, account.ID, replacement), ErrNotFound)
	var rev int64
	must(db.QueryRow(ctx, "SELECT revision FROM app.warehouse_sku_mapping WHERE id=$1::uuid AND status='confirmed'", replacement).Scan(&rev))
	if rev != 2 || mappingID == replacement {
		t.Fatal("mapping version did not advance")
	}
	_, err = repo.ConfirmMapping(ctx, owner, owner, in, evidenceFor(in))
	expect(err, ErrConflict)
	if _, err = db.Exec(ctx, "UPDATE app.warehouse_sku_mapping SET unit_cost_cny=1.005 WHERE id=$1::uuid", replacement); err == nil {
		t.Fatal("database rounded excessive monetary precision")
	}
	badEvidence := evidenceFor(in)
	badEvidence.parentCount = 2
	_, err = repo.ConfirmMapping(ctx, owner, owner, in, badEvidence)
	expect(err, ErrInvalid)
	badEvidence = evidenceFor(in)
	badEvidence.stockGoodsID = "wrong-parent"
	_, err = repo.ConfirmMapping(ctx, owner, owner, in, badEvidence)
	expect(err, ErrInvalid)
	// Concurrent confirmation of a new sales key must produce exactly one row.
	raceMapping := in
	raceMapping.ItemID = "MLM-race"
	raceMapping.ExpectedRevision = 0
	raceMapping.ExpectedMappingID = ""
	start = make(chan struct{})
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			_, err := repo.ConfirmMapping(ctx, owner, owner, raceMapping, evidenceFor(raceMapping))
			results <- err
		}()
	}
	close(start)
	a, b = <-results, <-results
	if !((a == nil && errors.Is(b, ErrConflict)) || (b == nil && errors.Is(a, ErrConflict))) {
		t.Fatalf("concurrent mapping confirmation: %v / %v", a, b)
	}
	// A second sales site shares the same physical SKU without duplicating cache rows.
	crossSite := in
	crossSite.SiteID = "MLB"
	crossSite.ChildSellerID = "9000000000000000003"
	crossSite.ItemID = "MLB123"
	crossSite.ExpectedRevision = 0
	crossSite.ExpectedMappingID = ""
	crossSiteID, err := repo.ConfirmMapping(ctx, owner, owner, crossSite, evidenceFor(crossSite))
	must(err)
	// Reject evidence for a SKU already tied to a different parent, even with a new sales key.
	badParent := crossSite
	badParent.ItemID = "MLB-wrong-parent"
	badParent.GoodsID = "wrong-parent"
	_, err = repo.ConfirmMapping(ctx, owner, owner, badParent, evidenceFor(badParent))
	expect(err, ErrConflict)
	for _, kind := range []string{"spec", "variant", "ratio", "class", "ambiguous"} {
		candidate := crossSite
		candidate.ItemID = "MLB-invalid-" + kind
		proof := evidenceFor(candidate)
		switch kind {
		case "spec":
			proof.sale.SpecSummary = "wrong spec"
		case "variant":
			candidate.VariantKey = ""
			proof.sale.VariantKey = ""
		case "ratio":
			proof.unitRatio = 2
		case "class":
			proof.goodsClass = 2
		case "ambiguous":
			proof.skuCount = 2
		}
		_, err = repo.ConfirmMapping(ctx, owner, owner, candidate, proof)
		expect(err, ErrInvalid)
	}
	t.Log("A03 concurrent confirmation and atomic revision CAS PASS")
	t.Log("A04 wrong parent, spec, missing variant, class, ratio and ambiguity rejection PASS")
	lease1, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	_, err = repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	expect(err, ErrConflict)
	_, err = db.Exec(ctx, "UPDATE app.procurement_accounts SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1::uuid", account.ID)
	must(err)
	lease2, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	must(repo.ReadLease(ctx, owner, account.ID, lease2))
	expect(repo.ReadLease(ctx, owner, account.ID, lease1), ErrConflict)
	if lease2.Epoch <= lease1.Epoch {
		t.Fatal("lease epoch did not advance")
	}
	zero, locked, onWay := int64(0), int64(3), int64(5)
	row := StockRow{GoodsSKUID: "sku-1", GoodsID: "goods-1", Available: &zero, Locked: &locked, OnWay: &onWay}
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease1, 1, []StockRow{row}, true), ErrConflict)
	row2 := row
	row2.GoodsSKUID = "sku-2"
	must(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease2, 1, []StockRow{row, row2}, true))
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
	mapped, err := repo.ListMappedStock(ctx, owner, account.ID, replacement)
	must(err)
	if len(mapped) != 1 || !mapped[0].UsableNow || mapped[0].GoodsSKUID != "sku-2" {
		t.Fatal("mapping projection did not return exact current stock")
	}
	scope := orderStockScope{storeID, "MLM", "remote", child, "101", account.ID, "0007"}
	_, err = db.Exec(ctx, `INSERT INTO app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,order_items)
 VALUES($1,'MLM','remote',$2,'101','paid','USD',10,now(),now(),
 '[{"element_id":"1","item_id":"MLM123","variation_id":"98765","quantity":2},{"element_id":"2","item_id":"MLM123","variation_id":"98765","quantity":3}]')`, storeID, child)
	must(err)
	balances, err := repo.readOrderStock(ctx, owner, scope)
	must(err)
	if b := balances["sku-2"]; len(balances) != 1 || b.required != 5 || b.available == nil || *b.available != 0 {
		t.Fatal("order demand or zero stock lost")
	}
	// A claimed refresh is temporarily unreadable. Only the actual
	// successful owner+lease CAS (synthetic tokens here) can preserve
	// the same authorization generation. A naked old fixture clear
	// without a valid lease is deliberately no longer a same-grant event.
	var refreshLease string
	must(db.QueryRow(ctx, `UPDATE app.meli_store_connections SET refresh_lock=gen_random_uuid(),
        refresh_lease_until=clock_timestamp()+interval '30 seconds' WHERE id=$1 RETURNING refresh_lock::text`, storeID).Scan(&refreshLease))
	_, err = repo.readOrderStock(ctx, owner, scope)
	expect(err, ErrNotFound)
	tag, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_ciphertext=$1,refresh_token_ciphertext=$2,
       access_token_expires_at=clock_timestamp()+interval '1 hour',status='connected',
       refresh_lock=NULL,refresh_lease_until=NULL,procurement_generation=NULL
       WHERE id=$3::uuid AND owner_user_id=$4::uuid AND refresh_lock=$5::uuid AND status='connected'`,
		[]byte("synthetic-renewed-access"), []byte("synthetic-renewed-refresh"), storeID, owner, refreshLease)
	must(err)
	if tag.RowsAffected() != 1 {
		t.Fatal("successful refresh fixture did not finish exact lease")
	}
	beforeRefreshGeneration := generation
	readGeneration()
	if generation != beforeRefreshGeneration {
		t.Fatal("valid same-grant refresh invalidated confirmed mapping")
	}
	balances, err = repo.readOrderStock(ctx, owner, scope)
	must(err)
	if balances["sku-2"].required != 5 {
		t.Fatal("same-grant refresh lost mapped order demand")
	}
	_, err = repo.readOrderStock(ctx, other, scope)
	expect(err, ErrNotFound)
	for _, bad := range []orderStockScope{
		{storeID, "MLM", "remote", child, "101", account.ID, "7"},
		{storeID, "MLM", "remote", child, "101", second.ID, "0007"},
		{storeID, "MLM", "remote", seller, "101", account.ID, "0007"},
	} {
		_, err = repo.readOrderStock(ctx, owner, bad)
		expect(err, ErrNotFound)
	}
	_, err = db.Exec(ctx, `UPDATE app.meli_orders SET order_items=order_items #- '{1,variation_id}' WHERE store_id=$1 AND order_id='101'`, storeID)
	must(err)
	_, err = repo.readOrderStock(ctx, owner, scope)
	expect(err, ErrNotFound)
	t.Log("order-to-stock exact scope and incomplete mapping rejection PASS")
	crossRows, err := repo.ListMappedStock(ctx, owner, account.ID, crossSiteID)
	must(err)
	if len(crossRows) != 1 || !crossRows[0].UsableNow || crossRows[0].GoodsSKUID != "sku-2" {
		t.Fatal("cross-site mapping failed to share physical stock")
	}
	var count int
	must(db.QueryRow(ctx, "SELECT count(*) FROM app.warehouse_stock_cache WHERE account_id=$1::uuid AND warehouse_id='0007' AND goods_sku_id='sku-2'", account.ID).Scan(&count))
	if count != 1 {
		t.Fatal("cross-site mapping duplicated stock")
	}
	t.Log("A03 cross-site physical stock dedup PASS")
	otherAccount, err := repo.CreatePendingAccount(ctx, other, "Separate stock", origin)
	must(err)
	_, err = repo.ActivateAccount(ctx, other, otherAccount.ID, 1, "tenant-other", "other-customer", "other-secret")
	must(err)
	otherDirectory, err := repo.AcquireSyncLease(ctx, other, otherAccount.ID, 20*time.Second)
	must(err)
	must(repo.UpsertWarehouses(ctx, other, otherAccount.ID, otherDirectory, []Warehouse{{ID: "0007"}}))
	otherLease, err := repo.AcquireSyncLease(ctx, other, otherAccount.ID, 20*time.Second)
	must(err)
	otherQty := int64(17)
	otherRow := row2
	otherRow.Available = &otherQty
	must(repo.PublishWarehouseSnapshot(ctx, other, otherAccount.ID, "0007", otherLease, 1, []StockRow{otherRow}, true))
	otherStock, err := repo.ListStock(ctx, other, otherAccount.ID, "sku-2", 5*time.Minute)
	must(err)
	if len(otherStock) != 1 || otherStock[0].Available == nil || *otherStock[0].Available != 17 {
		t.Fatal("second account stock missing")
	}
	mapped, err = repo.ListMappedStock(ctx, owner, account.ID, replacement)
	must(err)
	if len(mapped) != 1 || mapped[0].Available == nil || *mapped[0].Available != 0 {
		t.Fatal("second account overwrote first account")
	}
	mapped, err = repo.ListMappedStock(ctx, other, account.ID, replacement)
	must(err)
	if len(mapped) != 0 {
		t.Fatal("mapped stock crossed owner boundary")
	}
	_, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET marketplaces='[]'::jsonb WHERE id=$1::uuid", storeID)
	must(err)
	mapped, err = repo.ListMappedStock(ctx, owner, account.ID, replacement)
	must(err)
	if len(mapped) != 0 {
		t.Fatal("removed child still authorized")
	}
	_, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET marketplaces=$2::jsonb WHERE id=$1::uuid", storeID, markets)
	must(err)
	mapped, err = repo.ListMappedStock(ctx, owner, account.ID, replacement)
	must(err)
	if len(mapped) != 0 {
		t.Fatal("restored store resurrected old mapping")
	}
	_, err = db.Exec(ctx, `UPDATE app.meli_orders SET order_items=jsonb_set(order_items,'{1,variation_id}','"98765"') WHERE store_id=$1 AND order_id='101'`, storeID)
	must(err)
	_, err = repo.readOrderStock(ctx, owner, scope)
	expect(err, ErrNotFound)
	in.ExpectedRevision = rev
	in.ExpectedMappingID = replacement
	_, err = repo.ConfirmMapping(ctx, owner, owner, in, evidenceFor(in))
	expect(err, ErrNotFound)
	readGeneration()
	foreign := evidenceFor(in)
	foreign.customer = "other"
	_, err = repo.ConfirmMapping(ctx, owner, owner, in, foreign)
	expect(err, ErrNotFound)
	observed, err := repo.ListStock(ctx, owner, account.ID, in.GoodsSKUID, time.Minute)
	must(err)
	parent := goodsParent{id: "goods-1", class: 1}
	if len(observed) != 1 {
		t.Fatal("missing exact observation")
	}
	for _, wrong := range []string{"account", "stale"} {
		bad := observed[0]
		if wrong == "account" {
			bad.account = second.ID
		} else {
			bad.UsableNow = false
		}
		_, err = bindMappingEvidence(in, generation, "tenant-test", seller, "0007", active.AuthRevision, []goodsParent{parent}, []StockRow{bad})
		expect(err, ErrConflict)
	}
	prev := generation
	_, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET refresh_token_ciphertext=$2 WHERE id=$1", storeID, []byte("synthetic-rebind"))
	must(err)
	readGeneration()
	if generation == prev {
		t.Fatal("same scope OAuth rebind retained generation")
	}
	_, err = bindMappingEvidence(in, generation, "tenant-test", seller, "0007", active.AuthRevision, []goodsParent{parent, parent}, observed)
	expect(err, ErrInvalid)
	confirmed, err := bindMappingEvidence(in, generation, "tenant-test", seller, "0007", active.AuthRevision, []goodsParent{parent}, observed)
	must(err)
	replacement, err = repo.ConfirmMapping(ctx, owner, owner, in, confirmed)
	must(err)
	balances, err = repo.readOrderStock(ctx, owner, scope)
	must(err)
	if balances["sku-2"].required != 5 {
		t.Fatal("fresh confirmation did not restore exact order")
	}
	t.Log("R2 restored child rejects stale mapping, order and evidence before fresh CAS PASS")
	_, err = db.Exec(ctx, "UPDATE app.warehouse_stock_cache SET observed_at=clock_timestamp()-interval '6 minutes' WHERE account_id=$1::uuid AND goods_sku_id='sku-2'", account.ID)
	must(err)
	mapped, err = repo.ListMappedStock(ctx, owner, account.ID, replacement)
	must(err)
	if len(mapped) != 1 || mapped[0].UsableNow {
		t.Fatal("expired observation shown as usable")
	}
	exactLease, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	must(repo.PublishSKU(ctx, owner, account.ID, "0007", "sku-2", exactLease, 1, []StockRow{row2}, true))
	scopeLease, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	must(repo.PublishSKU(ctx, owner, account.ID, "0007", "sku-1", scopeLease, 1, nil, false))
	mapped, err = repo.ListMappedStock(ctx, owner, account.ID, replacement)
	must(err)
	if len(mapped) != 1 || !mapped[0].UsableNow {
		t.Fatal("failed exact SKU refresh invalidated unrelated SKU")
	}
	_, err = db.Exec(ctx, "UPDATE app.procurement_warehouses SET status='disabled',revision=revision+1 WHERE account_id=$1::uuid AND warehouse_id='0007'", account.ID)
	must(err)
	mapped, err = repo.ListMappedStock(ctx, owner, account.ID, replacement)
	must(err)
	if len(mapped) != 1 || mapped[0].UsableNow {
		t.Fatal("disabled warehouse remained usable")
	}
	// Restore the synthetic fixture for the following independent lease cases.
	_, err = db.Exec(ctx, "UPDATE app.procurement_warehouses SET status='active',revision=revision+1 WHERE account_id=$1::uuid AND warehouse_id='0007'", account.ID)
	must(err)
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
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease3, 3, []StockRow{bad}, true), ErrInvalid)
	bad.Available = nil
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease3, 3, []StockRow{bad}, true), ErrInvalid)
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease3, 3, []StockRow{row, row}, true), ErrInvalid)
	must(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease3, 3, nil, false))
	got, err = repo.ListStock(ctx, owner, account.ID, "sku-1", 5*time.Minute)
	must(err)
	if len(got) != 1 || got[0].UsableNow || got[0].Available == nil || *got[0].Available != 0 {
		t.Fatal("partial observation erased previous fact or marked it current")
	}
	// Mock HTTP runs only after the short lease transaction releases the pool.
	var held atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if db.Stat().AcquiredConns() != 0 {
			held.Store(true)
		}
		if req.URL.Query().Get("page") == "1" {
			_, _ = io.WriteString(w, `{"page":1,"total":2,"rows":[{"goodsId":"goods-1","goodsSkuId":"sku-1","available":9}]}`)
			return
		}
		// Delay the second page until the caller's context expires.
		<-req.Context().Done()
	}))
	defer server.Close()
	readPage := func(ctx context.Context, page int) (io.ReadCloser, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s?page=%d", server.URL, page), nil)
		if err != nil {
			return nil, err
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			return nil, err
		}
		return resp.Body, nil
	}
	slow, stopSlow := context.WithTimeout(ctx, 400*time.Millisecond)
	failedLease, err := repo.refreshIsolatedWarehouse(slow, owner, account.ID, "0007", 3, readPage)
	stopSlow()
	expect(err, ErrInvalid)
	if held.Load() {
		t.Fatal("database connection held during mock HTTP")
	}
	outcome, err := repo.ReadSyncReceipt(ctx, owner, account.ID, failedLease, "0007", "")
	must(err)
	if outcome != "stale" {
		t.Fatal("partial network failure did not record stale receipt")
	}
	got, err = repo.ListStock(ctx, owner, account.ID, "sku-1", 5*time.Minute)
	must(err)
	if len(got) != 1 || got[0].UsableNow || got[0].Available == nil || *got[0].Available != 0 {
		t.Fatal("partial page published or erased old observation")
	}
	// Simulate a lost application receipt AFTER a real PostgreSQL commit.
	lostLease, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	tx, txCtx, release, err := repo.beginBounded(ctx)
	must(err)
	err = finishLease(txCtx, lostCommitAck{Tx: tx}, account.ID, lostLease, "0007", "sku-1", "stale")
	release()
	expect(err, ErrCommitUnknown)
	outcome, err = repo.ReadSyncReceipt(ctx, owner, account.ID, lostLease, "0007", "sku-1")
	must(err)
	if outcome != "stale" {
		t.Fatal("lost commit receipt not resolved")
	}
	_, err = repo.ReadSyncReceipt(ctx, owner, account.ID, lostLease, "0007", "sku-2")
	expect(err, ErrCommitUnknown)
	_, err = repo.ReadSyncReceipt(ctx, other, account.ID, lostLease, "0007", "sku-1")
	expect(err, ErrCommitUnknown)
	t.Log("A05 explicit zero, missing and invalid quantities PASS")
	t.Log("A06 exact SKU scope, expired lease and failed page history PASS")
	// Hold the real account row lock from a different connection. The writer
	// must fail within its SQL budget and must not commit a lease.
	lockTx, err := db.Begin(ctx)
	must(err)
	_, err = lockTx.Exec(ctx, "SELECT id FROM app.procurement_accounts WHERE id=$1::uuid FOR UPDATE", account.ID)
	if err != nil {
		_ = lockTx.Rollback(ctx)
		t.Fatal(err)
	}
	lockStart := time.Now()
	_, lockErr := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	lockElapsed := time.Since(lockStart)
	must(lockTx.Rollback(ctx))
	if lockErr == nil || lockElapsed > 1500*time.Millisecond {
		t.Fatalf("SQL lock budget: %v after %v", lockErr, lockElapsed)
	}
	var idle bool
	must(db.QueryRow(ctx, "SELECT lease_token IS NULL FROM app.procurement_accounts WHERE id=$1::uuid", account.ID).Scan(&idle))
	if !idle {
		t.Fatal("timed out transaction created lease")
	}
	// Both pool connections are occupied: acquire must time out rather than wait indefinitely.
	hold1, err := db.Acquire(ctx)
	must(err)
	hold2, err := db.Acquire(ctx)
	if err != nil {
		hold1.Release()
		t.Fatal(err)
	}
	checks := []struct {
		name string
		run  func() error
	}{
		{"create", func() error { _, e := repo.CreatePendingAccount(ctx, owner, "blocked", origin); return e }},
		{"get", func() error { _, e := repo.GetAccount(ctx, owner, account.ID); return e }},
		{"activate", func() error {
			_, e := repo.ActivateAccount(ctx, owner, account.ID, active.CredentialRevision, "tenant-test", seller, "blocked")
			return e
		}},
		{"disconnect", func() error { return repo.DisconnectAccount(ctx, owner, account.ID, active.CredentialRevision) }},
		{"find", func() error { _, e := repo.FindBoundAccount(ctx, owner, "tenant-test", seller); return e }},
		{"stock", func() error { _, e := repo.ListStock(ctx, owner, account.ID, "sku-1", time.Minute); return e }},
		{"mapped", func() error { _, e := repo.ListMappedStock(ctx, owner, account.ID, replacement); return e }},
		{"lease", func() error { _, e := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second); return e }},
		{"lease receipt", func() error { return repo.ReadLease(ctx, owner, account.ID, lostLease) }},
		{"mapping receipt", func() error { return repo.ReadMappingReceipt(ctx, owner, account.ID, replacement) }},
		{"sync receipt", func() error {
			_, e := repo.ReadSyncReceipt(ctx, owner, account.ID, lostLease, "0007", "sku-1")
			return e
		}},
	}
	for _, check := range checks {
		began := time.Now()
		err := check.run()
		elapsed := time.Since(began)
		if !errors.Is(err, context.DeadlineExceeded) || elapsed > 750*time.Millisecond {
			hold2.Release()
			hold1.Release()
			t.Fatalf("pool budget %s: %v after %v", check.name, err, elapsed)
		}
	}
	hold2.Release()
	hold1.Release()
	t.Log("A07 R1 eleven pool acquisition paths PASS")
	t.Log("A07 HTTP pool isolation, SQL lock timeout, pool timeout and lost application receipt PASS")
	oldLease, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	rotated, err := repo.ActivateAccount(ctx, owner, account.ID, active.CredentialRevision, "tenant-test", seller, "rotated-secret")
	must(err)
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", oldLease, 3, []StockRow{row}, true), ErrConflict)
	expect(repo.UpsertWarehouses(ctx, owner, account.ID, oldLease, []Warehouse{{ID: "0007"}}), ErrConflict)
	mapped, err = repo.ListMappedStock(ctx, owner, account.ID, replacement)
	must(err)
	if len(mapped) != 0 {
		t.Fatal("old authorization mapping survived rotation")
	}
	lease4, err := repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	must(err)
	must(repo.DisconnectAccount(ctx, owner, account.ID, rotated.CredentialRevision))
	bound, err := repo.FindBoundAccount(ctx, owner, "tenant-test", seller)
	must(err)
	if bound.ID != account.ID || bound.Status != "disconnected" {
		t.Fatal("disconnected identity not retained for same-owner reconnect")
	}
	_, err = repo.FindBoundAccount(ctx, other, "tenant-test", seller)
	expect(err, ErrNotFound)
	expect(repo.PublishWarehouseSnapshot(ctx, owner, account.ID, "0007", lease4, 3, []StockRow{row}, true), ErrConflict)
	_, err = repo.AcquireSyncLease(ctx, owner, account.ID, 20*time.Second)
	expect(err, ErrConflict)
	_, err = repo.ActivateAccount(ctx, other, second.ID, 1, "tenant-test", seller, "other-secret")
	expect(err, ErrConflict)
	var cleared bool
	must(db.QueryRow(ctx, "SELECT encrypted_credentials IS NULL AND key_id IS NULL FROM app.procurement_accounts WHERE id=$1::uuid", account.ID).Scan(&cleared))
	if !cleared {
		t.Fatal("disconnect retained credentials")
	}
	// Reconnection keeps the identity, but invalidates observations under the old auth revision.
	reconnected, err := repo.ActivateAccount(ctx, owner, bound.ID, bound.CredentialRevision, "tenant-test", seller, "new-secret")
	must(err)
	if reconnected.ID != account.ID || reconnected.AuthRevision <= active.AuthRevision {
		t.Fatal("reconnect did not fence previous authorization")
	}
	t.Log("A02 rotation, disconnect and old lease fencing PASS")
	t.Log("A08 cross-account, store child, freshness and disabled warehouse projection PASS")
	var rlsCount int
	must(db.QueryRow(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
WHERE n.nspname='app' AND c.relrowsecurity AND c.relname IN ('procurement_accounts','procurement_warehouses','warehouse_sku_mapping','warehouse_stock_cache')`).Scan(&rlsCount))
	if rlsCount != 4 {
		t.Fatalf("RLS enabled on %d of 4 tables", rlsCount)
	}
	t.Log("A01 disconnected identity retention, reconnect and RLS PASS")
}

// lostCommitAck exercises the real commit and the production commitBounded
// error classification, without claiming a network-level disconnect.
type lostCommitAck struct{ pgx.Tx }

func (tx lostCommitAck) Commit(ctx context.Context) error {
	if err := tx.Tx.Commit(ctx); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}
