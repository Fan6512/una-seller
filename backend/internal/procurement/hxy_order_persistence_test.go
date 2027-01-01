package procurement

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed testdata/hxy_order_read_b1_schema.sql
var storedHXYSchema string

func TestHXYCoreTokenDeadline(t *testing.T) {
	now := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name                  string
		token, approval, want time.Time
	}{
		{"token earlier", now, now.Add(time.Minute), now},
		{"approval earlier", now.Add(time.Minute), now, now},
		{"equal", now, now, now},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stamp := hxyCoreTokenStamp{expires: tc.token}
			deadline := stamp.deadline(tc.approval)
			if !deadline.Equal(tc.want) || !tc.want.Add(-time.Nanosecond).Before(deadline) || tc.want.Before(deadline) || tc.want.Add(time.Nanosecond).Before(deadline) {
				t.Fatal("expiry boundary must be strict and cannot extend token or approval")
			}
		})
	}
}

func TestHXYStoredOrderPilotPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("disposable TEST_DATABASE_URL required")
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
	dbname := fmt.Sprintf("pur_hxy_read_%d_test", time.Now().UnixNano())
	quoted := pgx.Identifier{dbname}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	defer func() {
		done, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, e := admin.Exec(done, "DROP DATABASE "+quoted); e != nil {
			t.Error(e)
		}
	}()
	cfg.ConnConfig.Database = dbname
	cfg.MaxConns = 2
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(ctx, q, args...); must(e) }
	var version int
	must(db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version))
	if version/10000 != 17 {
		t.Fatalf("expected PG17, got %d", version)
	}
	must(migrations.Apply(ctx, db))
	must(migrations.Apply(ctx, db))
	var absent bool
	must(db.QueryRow(ctx, `SELECT to_regclass('app.procurement_hxy_shop_bindings') IS NULL
  AND to_regclass('app.procurement_hxy_order_read_approvals') IS NULL
  AND to_regclass('app.procurement_accounts') IS NULL`).Scan(&absent))
	if !absent {
		t.Fatal("production migrations created the offline HXY candidate")
	}
	for _, schema := range []string{isolatedSchemaSQL, storedHXYSchema, storedHXYSchema} {
		c, e := db.Acquire(ctx)
		must(e)
		_, e = c.Conn().PgConn().Exec(ctx, schema).ReadAll()
		c.Release()
		must(e)
	}
	var private bool
	must(db.QueryRow(ctx, `SELECT count(*)=2 AND bool_and(relrowsecurity) AND bool_and(NOT EXISTS
  (SELECT FROM aclexplode(coalesce(c.relacl,acldefault('r',c.relowner))) a WHERE a.grantee=0))
  FROM pg_class c WHERE oid IN ('app.procurement_hxy_shop_bindings'::regclass,'app.procurement_hxy_order_read_approvals'::regclass)`).Scan(&private))
	if !private {
		t.Fatal("candidate tables are not private")
	}
	cipher, e := NewCredentialCipher(make([]byte, 32), "fixture")
	must(e)
	repo, e := NewRepository(db, cipher)
	must(e)
	example, fixture := hxyExample(t)
	var other string
	must(db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&other))
	type sample struct{ owner, store, account, binding, approval, child, market string }
	n := 0
	setup := func(expired bool) sample {
		t.Helper()
		n++
		var v sample
		parent := fmt.Sprint(91000000 + 10*n)
		v.child = fmt.Sprint(91000001 + 10*n)
		v.market = fmt.Sprintf(`[{"user_id":"%s","site_id":"MLB","logistic_type":"remote"}]`, v.child)
		must(db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&v.owner))
		must(db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
  VALUES($1,$2,'connected','\x01','\x02',clock_timestamp()+interval '1 hour',$3,'verified') RETURNING id::text`, v.owner, parent, v.market).Scan(&v.store))
		a, e := repo.CreatePendingAccount(ctx, v.owner, "synthetic", "https://jiahong.huoxiaoyi.com/api/open/developer_platform")
		must(e)
		a, e = repo.ActivateAccount(ctx, v.owner, a.ID, a.CredentialRevision, "tenant-"+v.owner, example.externalAccount, "only-synthetic")
		must(e)
		v.account = a.ID
		exec(`INSERT INTO app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,order_items,shipment_id,shipment_snapshot)
  VALUES($1,'MLB','remote',$2,$3,'paid','USD',15,clock_timestamp(),clock_timestamp(),'[{"quantity":2}]','OFFICIAL-PLACEHOLDER','{"shipment_id":"OFFICIAL-PLACEHOLDER","tracking_number":"INT-001"}')`, v.store, v.child, example.order)
		exec(`INSERT INTO app.meli_order_purchases(store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny,purchase_tracking_number)
   VALUES($1,'MLB','remote',$2,$3,'',39,'DOM-TEST')`, v.store, v.child, example.order)
		must(db.QueryRow(ctx, `INSERT INTO app.procurement_hxy_shop_bindings(owner_user_id,account_id,store_id,parent_seller_id,child_seller_id,site_id,logistic_type,store_generation,
  tenant,customer_id,external_account_id,shop_id,platform_shop_id,auth_revision,credential_revision)
  SELECT c.owner_user_id,a.id,c.id,c.seller_id,$3,'MLB','remote',c.procurement_generation,a.canonical_tenant,$4,a.external_account_id,'SHOP',$5,a.auth_revision,a.credential_revision
  FROM app.meli_store_connections c JOIN app.procurement_accounts a USING(owner_user_id) WHERE c.id=$1 AND a.id=$2 RETURNING id::text`, v.store, v.account, v.child, example.customer, example.platformShop).Scan(&v.binding))
		must(db.QueryRow(ctx, `INSERT INTO app.procurement_hxy_order_read_approvals(owner_user_id,binding_id,order_id,binding_revision,order_updated_at,purchase_updated_at,approved_at,valid_through)
  SELECT b.owner_user_id,b.id,o.order_id,b.binding_revision,o.updated_at,p.updated_at,
   CASE WHEN $3 THEN clock_timestamp()-interval '2 minutes' ELSE clock_timestamp() END,
   CASE WHEN $3 THEN clock_timestamp()-interval '1 minute' ELSE clock_timestamp()+interval '2 minutes' END
  FROM app.procurement_hxy_shop_bindings b JOIN app.meli_orders o ON (o.store_id,o.site_id,o.logistic_type,o.seller_id)=(b.store_id,b.site_id,b.logistic_type,b.child_seller_id)
  JOIN app.meli_order_purchases p ON (p.store_id,p.site_id,p.logistic_type,p.seller_id,p.order_id)=(o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)
  WHERE b.id=$1 AND o.order_id=$2 RETURNING id::text`, v.binding, example.order, expired).Scan(&v.approval))
		return v
	}
	state := func(v sample, want string, pages int) {
		t.Helper()
		var state string
		var count int
		must(db.QueryRow(ctx, `SELECT state,pages_reserved FROM app.procurement_hxy_order_read_approvals WHERE id=$1`, v.approval).Scan(&state, &count))
		if state != want || count != pages {
			t.Fatalf("durable receipt=%s/%d want %s/%d", state, count, want, pages)
		}
	}
	read := func(v sample, calls *atomic.Int32, change func(int), empty, wrongShop bool) hxyOrderReadOne {
		return func(c context.Context, q hxyOrderRequest) (int, io.ReadCloser, error) {
			i := int(calls.Add(1)) - 1
			if i >= len(fixture) || q.tab != fixture[i].request.tab || q.scope.store != v.store || q.scope.seller != v.child || q.scope.order != example.order {
				t.Fatal("unexpected dispatch")
			}
			if db.Stat().AcquiredConns() != 0 {
				t.Fatal("held SQL connection while reading")
			}
			// The permit is committed before this synthetic reader begins.
			state(v, "running", i+1)
			if change != nil {
				change(i + 1)
			}
			body := string(fixture[i].body)
			if empty {
				body = hxyEmpty
			}
			if wrongShop {
				body = strings.ReplaceAll(body, `"shopId": "SHOP"`, `"shopId":"UNBOUND"`)
			}
			return 200, io.NopCloser(strings.NewReader(body)), nil
		}
	}
	deny := func(v sample, who string) {
		t.Helper()
		p, e := repo.runStoredHXYOrder(ctx, who, v.approval, func(context.Context, hxyOrderRequest) (int, io.ReadCloser, error) {
			t.Fatal("forbidden dispatch")
			return 0, nil, nil
		})
		if e == nil || p != (hxyOrderProjection{}) {
			t.Fatalf("unexpected read %#v %v", p, e)
		}
	}
	t.Run("signed_transport_requires_durable_reservation", func(t *testing.T) {
		v := setup(false)
		stored, e := repo.withHXYRead(ctx, v.owner, v.approval, nil)
		must(e)
		scope := stored.evidence.approval.scope
		plan, e := planHXYOrderReads(scope)
		must(e)
		transport, e := newHXYOrderHTTPReader(scope, hxySignedFixtureBase, "synthetic-app", "dummy")
		must(e)
		calls := 0
		transport.client.Transport = hxyFixtureRoundTrip(func(request *http.Request) (*http.Response, error) {
			if calls >= len(fixture) || db.Stat().AcquiredConns() != 0 {
				t.Fatal("unreserved/extra request or SQL connection held")
			}
			state(v, "running", calls+1)
			assertHXYSignedRequest(t, request, plan[calls])
			body := fixture[calls].body
			calls++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body))), ContentLength: int64(len(body))}, nil
		})
		if p, e := readHXYPilotPage(ctx, plan[0], transport.read); !errors.Is(e, errHXYOrderReadStopped) || len(p.body) != 0 || calls != 0 {
			t.Fatal("transport used without stored-page permit")
		}
		p, e := repo.runStoredHXYOrder(ctx, v.owner, v.approval, transport.read)
		must(e)
		if calls != 6 || p.warehouseMeaning != "pending_processing" || p.domesticTracking != "match" || p.officialShipment != "not_provided" {
			t.Fatal("signed round did not produce scoped evidence", calls, p)
		}
		state(v, "observed", 6)
		if _, e := repo.runStoredHXYOrder(ctx, v.owner, v.approval, transport.read); e == nil || calls != 6 {
			t.Fatal("stored signed round replayed")
		}
	})
	t.Run("exact_receipt_manual_unchanged", func(t *testing.T) {
		v := setup(false)
		var calls atomic.Int32
		deny(v, other)
		p, e := repo.runStoredHXYOrder(ctx, v.owner, v.approval, read(v, &calls, nil, false, false))
		must(e)
		if calls.Load() != 6 || p.warehouseMeaning != "pending_processing" || p.domesticTracking != "match" || p.purchase1688Reference != "not_reported" || p.officialShipment != "not_provided" {
			t.Fatalf("projection %#v calls=%d", p, calls.Load())
		}
		state(v, "observed", 6)
		var link SalesLink
		var revision time.Time
		link.Owner, link.Store, link.Child, link.Site, link.Logistic, link.Order, link.Tracking = v.owner, v.store, v.child, "MLB", "remote", example.order, "DOM-TEST"
		must(db.QueryRow(ctx, `SELECT c.seller_id,c.procurement_generation::text,o.updated_at,p.updated_at
 FROM app.meli_store_connections c JOIN app.meli_orders o ON c.id=o.store_id JOIN app.meli_order_purchases p ON p.store_id=c.id WHERE c.id=$1`, v.store).Scan(&link.Parent, &link.Generation, &link.UpdatedAt, &revision))
		link.ManualRevision = revision.Format(time.RFC3339Nano)
		snapshot := func(context.Context) (SalesLink, error) { return link, nil }
		h := HXYTracking{Receipts: repo}
		report, e := h.Read(ctx, snapshot)
		must(e)
		if report.Domestic != "match" || report.Warehouse != "unknown" || report.Processing != "pending_processing" || report.International != "INT-001" {
			t.Fatal(report)
		}
		for _, status := range []string{"not_received", "received", "forwarded", "exception", "unexpected"} {
			h.Warehouse = func(_ context.Context, s ParcelScope) (WarehouseEvent, error) {
				return WarehouseEvent{Scope: s, ObservedAt: time.Now(), State: status}, nil
			}
			report, e = h.Read(ctx, snapshot)
			must(e)
			if status == "unexpected" {
				status = "unknown"
			}
			if report.Warehouse != status || calls.Load() != 6 {
				t.Fatal(report, calls.Load())
			}
		}
		h.Warehouse = func(_ context.Context, s ParcelScope) (WarehouseEvent, error) {
			s.Link.Tracking = "OTHER"
			return WarehouseEvent{Scope: s, ObservedAt: time.Now(), State: "received"}, nil
		}
		report, e = h.Read(ctx, snapshot)
		must(e)
		if report.Warehouse != "unknown" {
			t.Fatal("other parcel accepted")
		}
		recovered, e := repo.readStoredHXYOrderReceipt(ctx, v.owner, v.approval)
		must(e)
		if recovered != p {
			t.Fatal("receipt changed")
		}
		dead, stop := context.WithCancel(ctx)
		stop()
		if p, e := repo.readStoredHXYOrderReceipt(dead, v.owner, v.approval); e == nil || p != (hxyOrderProjection{}) {
			t.Fatal("canceled receipt exposed")
		}

		deny(v, v.owner)
		var cost, purchase, tracking, shipment, raw string
		must(db.QueryRow(ctx, `SELECT p.cost_cny::text,p.purchase_order_id,p.purchase_tracking_number,o.shipment_id,q.projection::text
  FROM app.meli_order_purchases p JOIN app.meli_orders o USING(store_id,site_id,logistic_type,seller_id,order_id)
  CROSS JOIN app.procurement_hxy_order_read_approvals q WHERE q.id=$1 AND o.store_id=$2`, v.approval, v.store).Scan(&cost, &purchase, &tracking, &shipment, &raw))
		if cost != "39.00" || purchase != "" || tracking != "DOM-TEST" || shipment != "OFFICIAL-PLACEHOLDER" || strings.Contains(raw, "DOM-TEST") || strings.Contains(raw, example.customer) {
			t.Fatal("foreign observation changed or copied manual evidence")
		}
		if _, e = db.Exec(ctx, `UPDATE app.procurement_hxy_order_read_approvals SET state='approved',pages_reserved=0,projection=NULL WHERE id=$1`, v.approval); e == nil {
			t.Fatal("terminal receipt reset")
		}
		if _, e = db.Exec(ctx, `DELETE FROM app.procurement_hxy_order_read_approvals WHERE id=$1`, v.approval); e == nil {
			t.Fatal("terminal receipt deleted")
		}

		exec(`UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1`, v.store)
		if _, e = repo.readStoredHXYOrderReceipt(ctx, v.owner, v.approval); !errors.Is(e, ErrConflict) {
			t.Fatal("stale readback", e)
		}
	})
	// Perform exactly the complete refresh-lease CAS with a synthetic token
	// and a database-assigned expiry, preserving the original grant.
	renewCore := func(t *testing.T, v sample, ttl time.Duration) time.Time {
		t.Helper()
		var generation, lease, current string
		var expiry time.Time
		err := db.QueryRow(ctx, `UPDATE app.meli_store_connections
 SET refresh_lock=gen_random_uuid(),refresh_lease_until=clock_timestamp()+interval '30 seconds'
 WHERE id=$1 AND owner_user_id=$2 AND refresh_lock IS NULL RETURNING procurement_generation::text,refresh_lock::text`,
			v.store, v.owner).Scan(&generation, &lease)
		if err != nil {
			t.Fatal(err)
		}
		err = db.QueryRow(ctx, `UPDATE app.meli_store_connections
 SET access_token_ciphertext=$1,refresh_token_ciphertext=$2,access_token_expires_at=clock_timestamp()+make_interval(secs=>$6::double precision),
 refresh_lock=NULL,refresh_lease_until=NULL,procurement_generation=NULL
 WHERE id=$3 AND owner_user_id=$4 AND refresh_lock=$5 AND status='connected' RETURNING procurement_generation::text,access_token_expires_at`,
			[]byte("synthetic-access-"+lease), []byte("synthetic-refresh-"+lease), v.store, v.owner, lease, ttl.Seconds()).Scan(&current, &expiry)
		if err != nil || current != generation {
			t.Fatal("complete ordinary refresh revoked its stable grant", err)
		}
		return expiry
	}
	t.Run("core_expiry_bounds_in_flight_read", func(t *testing.T) {
		v := setup(false)
		// The DB token expires at (and therefore before the end of) the
		// usual per-page budget. Wait for cancellation, not a guessed sleep.
		expiry := renewCore(t, v, hxyPilotPageTimeout)
		calls := 0
		p, e := repo.runStoredHXYOrder(ctx, v.owner, v.approval, func(c context.Context, q hxyOrderRequest) (int, io.ReadCloser, error) {
			calls++
			state(v, "running", 1)
			deadline, ok := c.Deadline()
			if !ok || !deadline.Equal(expiry) {
				t.Fatal("page did not inherit the exact earlier Core expiry", deadline, expiry)
			}
			<-c.Done()
			return 200, io.NopCloser(strings.NewReader(hxyEmpty)), nil
		})
		if e == nil || p != (hxyOrderProjection{}) || calls != 1 {
			t.Fatalf("expired token exposed projection or extra page: calls=%d error=%v", calls, e)
		}
		state(v, "stopped", 1)
	})
	// A complete ordinary renewal is deliberately NOT a new grant. It seals
	// an executing round only, and must not destroy the reusable merchant
	// binding, an unused approval, or a completed, still-authorized receipt.
	for _, cut := range []int{1, 6} {
		t.Run(fmt.Sprintf("ordinary_core_refresh_after_page_%d", cut), func(t *testing.T) {
			v := setup(false)
			var calls atomic.Int32
			p, e := repo.runStoredHXYOrder(ctx, v.owner, v.approval, read(v, &calls, func(i int) {
				if i == cut {
					renewCore(t, v, time.Hour)
				}
			}, false, false))
			if e == nil || p != (hxyOrderProjection{}) || int(calls.Load()) != cut {
				t.Fatalf("renewal crossed in-flight fence: pages=%d, error=%v", calls.Load(), e)
			}
			state(v, "stopped", cut)
			if p, e := repo.readStoredHXYOrderReceipt(ctx, v.owner, v.approval); e == nil || p != (hxyOrderProjection{}) {
				t.Fatal("interrupted observation exposed")
			}
			deny(v, v.owner)
			// Only a new explicit synthetic approval may dispatch another round.
			var fresh string
			err := db.QueryRow(ctx, `INSERT INTO app.procurement_hxy_order_read_approvals(owner_user_id,binding_id,order_id,binding_revision,order_updated_at,purchase_updated_at,valid_through)
 SELECT owner_user_id,binding_id,order_id,binding_revision,order_updated_at,purchase_updated_at,clock_timestamp()+interval '2 minutes'
 FROM app.procurement_hxy_order_read_approvals WHERE id=$1 RETURNING id::text`, v.approval).Scan(&fresh)
			if err != nil {
				t.Fatal(err)
			}
			v.approval = fresh
			renewCore(t, v, time.Hour) // unused approval is bound to grant, not the old token
			calls.Store(0)
			p, e = repo.runStoredHXYOrder(ctx, v.owner, v.approval, read(v, &calls, nil, false, false))
			if e != nil || calls.Load() != 6 || p.warehouseMeaning != "pending_processing" {
				t.Fatal("fresh approval under unchanged grant failed", e)
			}
			state(v, "observed", 6)
			renewCore(t, v, time.Hour) // completed receipt likewise belongs to the stable grant
			if recovered, e := repo.readStoredHXYOrderReceipt(ctx, v.owner, v.approval); e != nil || recovered != p {
				t.Fatal("ordinary renewal discarded completed receipt", e)
			}
		})
	}
	t.Run("not_observed_is_not_absence", func(t *testing.T) {
		v := setup(false)
		var calls atomic.Int32
		p, e := repo.runStoredHXYOrder(ctx, v.owner, v.approval, read(v, &calls, nil, true, false))
		if p != (hxyOrderProjection{}) || !errors.Is(e, errHXYOrderNotObserved) || calls.Load() != 6 {
			t.Fatal("empty observation", e)
		}
		state(v, "not_observed", 6)
		deny(v, v.owner)
	})
	for _, name := range []string{"store_ABA", "merchant_revoked", "account_disconnected", "credential_changed", "purchase_changed_final", "wrong_shop", "provider_failure"} {
		t.Run(name, func(t *testing.T) {
			v := setup(false)
			var calls atomic.Int32
			cut := 1
			if name == "purchase_changed_final" {
				cut = 6
			}
			if name == "wrong_shop" {
				cut = 3
			}
			callback := read(v, &calls, func(i int) {
				if i != cut {
					return
				}
				switch name {
				case "store_ABA":
					exec(`UPDATE app.meli_store_connections SET marketplaces='[]' WHERE id=$1`, v.store)
					exec(`UPDATE app.meli_store_connections SET marketplaces=$2 WHERE id=$1`, v.store, v.market)
				case "merchant_revoked":
					exec(`UPDATE app.procurement_hxy_shop_bindings SET active=false,binding_revision=binding_revision+1 WHERE id=$1`, v.binding)
				case "account_disconnected":
					acct, e := repo.GetAccount(ctx, v.owner, v.account)
					must(e)
					must(repo.DisconnectAccount(ctx, v.owner, v.account, acct.CredentialRevision))
				case "credential_changed":
					exec(`UPDATE app.procurement_accounts SET credential_revision=credential_revision+1 WHERE id=$1`, v.account)
				case "purchase_changed_final":
					exec(`UPDATE app.meli_order_purchases SET cost_cny=40,updated_at=clock_timestamp()+interval '1 second' WHERE store_id=$1`, v.store)
				}
			}, false, name == "wrong_shop")
			if name == "provider_failure" {
				base := callback
				callback = func(c context.Context, q hxyOrderRequest) (int, io.ReadCloser, error) {
					_, body, e := base(c, q)
					if e != nil {
						return 0, body, e
					}
					return 429, body, nil
				}
			}
			p, e := repo.runStoredHXYOrder(ctx, v.owner, v.approval, callback)
			if e == nil || p != (hxyOrderProjection{}) || int(calls.Load()) != cut {
				t.Fatalf("invalid scope dispatched %d page(s), result=%v error=%v", calls.Load(), p, e)
			}
			state(v, "stopped", cut)
			if _, e = repo.readStoredHXYOrderReceipt(ctx, v.owner, v.approval); e == nil {
				t.Fatal("partial receipt exposed")
			}
			deny(v, v.owner)
		})
	}
	t.Run("one_shot_concurrent_process_and_pause", func(t *testing.T) {
		v := setup(false)
		var calls atomic.Int32
		entered, unblock, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		base := read(v, &calls, func(i int) {
			if i == 1 {
				close(entered)
				<-unblock
			}
		}, false, false)
		go func() { _, e := repo.runStoredHXYOrder(ctx, v.owner, v.approval, base); done <- e }()
		select {
		case <-entered:
		case e := <-done:
			t.Fatalf("never dispatched %v", e)
		case <-ctx.Done():
			t.Fatal("timeout")
		}
		otherPool, e := pgxpool.NewWithConfig(ctx, cfg)
		must(e)
		defer otherPool.Close()
		otherRepo, e := NewRepository(otherPool, cipher)
		must(e)
		if _, e = otherRepo.runStoredHXYOrder(ctx, v.owner, v.approval, func(context.Context, hxyOrderRequest) (int, io.ReadCloser, error) {
			t.Fatal("second repository dispatched")
			return 0, nil, nil
		}); !errors.Is(e, ErrConflict) {
			t.Fatalf("second repository claim %v", e)
		}
		close(unblock)
		must(<-done)
		state(v, "observed", 6)
	})
	t.Run("cross_owner_merchant_account_rejected", func(t *testing.T) {
		v, foreign := setup(false), setup(false)
		var fakeBinding, fakeApproval string
		must(db.QueryRow(ctx, `INSERT INTO app.procurement_hxy_shop_bindings(owner_user_id,account_id,store_id,parent_seller_id,child_seller_id,site_id,logistic_type,store_generation,tenant,customer_id,external_account_id,shop_id,platform_shop_id,auth_revision,credential_revision)
         SELECT b.owner_user_id,$2,b.store_id,b.parent_seller_id,b.child_seller_id,b.site_id,b.logistic_type,b.store_generation,a.canonical_tenant,b.customer_id,a.external_account_id,b.shop_id,b.platform_shop_id,a.auth_revision,a.credential_revision
         FROM app.procurement_hxy_shop_bindings b JOIN app.procurement_accounts a ON a.id=$2 WHERE b.id=$1 RETURNING id::text`, v.binding, foreign.account).Scan(&fakeBinding))
		must(db.QueryRow(ctx, `INSERT INTO app.procurement_hxy_order_read_approvals(owner_user_id,binding_id,order_id,binding_revision,order_updated_at,purchase_updated_at,valid_through)
         SELECT owner_user_id,$2,order_id,binding_revision,order_updated_at,purchase_updated_at,clock_timestamp()+interval '1 minute'
         FROM app.procurement_hxy_order_read_approvals WHERE id=$1 RETURNING id::text`, v.approval, fakeBinding).Scan(&fakeApproval))
		v.approval = fakeApproval
		deny(v, v.owner)
		state(v, "approved", 0)
	})
	t.Run("future_approval_refused_even_if_corrupt", func(t *testing.T) {
		v := setup(true)
		must(repo.stopHXYRead(ctx, v.owner, v.approval, true))
		insert := `INSERT INTO app.procurement_hxy_order_read_approvals(owner_user_id,binding_id,order_id,binding_revision,order_updated_at,purchase_updated_at,approved_at,valid_through)
       SELECT owner_user_id,binding_id,order_id,binding_revision,order_updated_at,purchase_updated_at,
        clock_timestamp()+interval '1 day',clock_timestamp()+interval '1 day 2 minutes'
       FROM app.procurement_hxy_order_read_approvals WHERE id=$1 RETURNING id::text`
		var id string
		if err := db.QueryRow(ctx, insert, v.approval).Scan(&id); err == nil || !strings.Contains(err.Error(), "current and unconsumed") {
			t.Fatalf("future approval INSERT accepted/unexpected error %v", err)
		}
		// Corrupt historical fixture only: exercise the independent read fence.
		exec("ALTER TABLE app.procurement_hxy_order_read_approvals DISABLE TRIGGER guard_test_hxy_order_read")
		must(db.QueryRow(ctx, insert, v.approval).Scan(&id))
		exec("ALTER TABLE app.procurement_hxy_order_read_approvals ENABLE TRIGGER guard_test_hxy_order_read")
		v.approval = id
		deny(v, v.owner)
		state(v, "approved", 0)
	})
	t.Run("expired_and_stranded_approval_no_replay", func(t *testing.T) {
		v := setup(true)
		deny(v, v.owner)
		must(repo.stopHXYRead(ctx, v.owner, v.approval, true))
		state(v, "stopped", 0)
		x := setup(false)
		exec(`UPDATE app.procurement_hxy_order_read_approvals SET state='running' WHERE id=$1`, x.approval)
		exec(`UPDATE app.procurement_hxy_order_read_approvals SET pages_reserved=1 WHERE id=$1`, x.approval)
		deny(x, x.owner)
		state(x, "running", 1)
		if err := repo.stopHXYRead(ctx, x.owner, x.approval, true); !errors.Is(err, ErrConflict) {
			t.Fatalf("unexpired closure falsely acknowledged: %v", err)
		}
		state(x, "running", 1)
		if _, e = db.Exec(ctx, `UPDATE app.procurement_hxy_order_read_approvals SET pages_reserved=0 WHERE id=$1`, x.approval); e == nil {
			t.Fatal("rewound dispatched-page receipt")
		}
	})
}
