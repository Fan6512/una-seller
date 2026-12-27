//go:build joint_upgrade_rehearsal

package meli

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The release lane seeds a dedicated 0059 DB before the standard binary runs.
func TestJointStoreAndProductUpgrade(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	const product = "66666666-6666-4666-8666-666666666666"
	const shopA = "77777777-7777-4777-8777-777777777777"
	const shopB = "88888888-8888-4888-8888-888888888888"
	const originalRequest = "99999999-9999-4999-8999-999999999999"
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(os.Getenv("JOINT_UPGRADE_DATABASE_URL"))
	if err != nil || cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Database != "synthetic_0059" {
		t.Fatal("isolated synthetic_0059 database required")
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /oauth/token":
			fmt.Fprint(w, `{"access_token":"synthetic-new","refresh_token":"synthetic-refresh","expires_in":10800}`)
		case "GET /users/me":
			fmt.Fprint(w, `{"id":71001,"nickname":"Synthetic recovered","site_id":"CBT","status":{"sell":{"allow":true}}}`)
		case "GET /marketplace/users/71001":
			fmt.Fprint(w, `{"user_id":71001,"site_id":"CBT","marketplaces":[{"user_id":71011,"site_id":"MLB","logistic_type":"remote","business_model":"CBT CN International Drop Shipping","user_product":true}]}`)
		default:
			t.Errorf("unexpected mock request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()
	service, err := NewService(db, Config{ClientID: "synthetic", ClientSecret: "synthetic", RedirectURI: "https://example.test" + CallbackPath, TokenEncryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), PKCE: true, StoreUnbindEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	service.apiURL = mock.URL
	products := collections.Store{DB: db}
	history := func(visible bool) {
		t.Helper()
		rows, e := service.PublicationHistoryWithItems(ctx, owner, "100001", "success", 0)
		if e != nil {
			t.Fatal(e)
		}
		if !visible {
			if len(rows) != 0 {
				t.Fatal("unbound shop history visible")
			}
			return
		}
		if len(rows) != 1 || rows[0].RequestID != originalRequest || rows[0].ProductID != product || rows[0].ProductNumber != "100001" || rows[0].StoreID != shopA {
			t.Fatalf("original history or number lost: %+v", rows)
		}
	}
	archivedProduct := func(archived bool) collections.OwnProduct {
		t.Helper()
		p, e := products.GetOwnProduct(ctx, owner, product)
		if e != nil || p.ProductNumber != "100001" || p.Archived != archived {
			t.Fatalf("unexpected product %v %v: %v", p.ProductNumber, p.Archived, e)
		}
		return p
	}
	history(true)
	p := archivedProduct(false)
	if err = products.SetProductArchive(ctx, owner, []collections.ProductSelection{{ID: product, Revision: p.Revision}}, true); err != nil {
		t.Fatal(err)
	}
	p = archivedProduct(true)
	history(true)
	// Otherwise eligible synthetic approval for the other shop; no prior attempt.
	_, err = db.Exec(ctx, `INSERT INTO app.cbt_publication_inputs(owner_user_id,own_product_id,store_id,product_revision,site_id,parent_seller_id,site_seller_id,listing_type_id,pictures_by_variant,approved_until)
 VALUES($1,$2,$3,$4,'MLB','72001','72011','gold_special','{}',now()+interval '5 minutes')`, owner, product, shopB, p.Revision)
	if err != nil {
		t.Fatal(err)
	}
	var auth AuthorizedStore
	if err = db.QueryRow(ctx, `SELECT access_token_ciphertext,marketplaces FROM app.meli_store_connections WHERE id=$1`, shopB).Scan(&auth.accessCipher, &auth.marketsJSON); err != nil {
		t.Fatal(err)
	}
	_, err = service.reservePublication(ctx, owner, product, PublicationConfirmation{StoreID: shopB, Site: "MLB", Revision: p.Revision, TitleMode: publication.PlatformAuto}, auth, publication.ReadbackScope{ParentSellerID: "72001", SiteSellerID: "72011", Site: "MLB", Logistic: "remote"}, publicationApproval{listingType: "gold_special"}, []byte("{}"), publication.Prepared{Body: []byte("{}")})
	if !errors.Is(err, ErrPublicationConflict) {
		t.Fatalf("archived product accepted a new reservation: %v", err)
	}
	var version time.Time
	if err = db.QueryRow(ctx, "SELECT updated_at FROM app.meli_store_connections WHERE id=$1", shopA).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err = service.Unbind(ctx, owner, shopA, version); err != nil {
		t.Fatal(err)
	}
	history(false)
	stores, err := service.List(ctx, owner)
	if err != nil || len(stores) != 1 || stores[0].ID != shopB {
		t.Fatalf("unbinding one shop changed sibling: %v", err)
	}
	finance := func(store string, want bool) FinanceReport {
		t.Helper()
		r, e := service.FinanceReport(ctx, owner, store, "MLB", "2026-01-01", "2026-01-01")
		if e != nil || r.ScopeAvailable != want || (r.Metrics != nil) != want || !want && len(r.Rows) != 0 {
			t.Fatalf("finance availability for %q: %t, want %t: %v", store, r.ScopeAvailable, want, e)
		}
		return r
	}
	all := finance("", true)
	finance(shopA, false)
	sibling := finance(shopB, true)
	if sibling.Metrics.ObservedOrders != 1 || len(sibling.Rows) != 1 || !reflect.DeepEqual(all.Metrics, sibling.Metrics) || !reflect.DeepEqual(all.Rows, sibling.Rows) {
		t.Fatalf("all-store report must match the still bound sibling; counts %d/%d", all.Metrics.ObservedOrders, sibling.Metrics.ObservedOrders)
	}
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	archivedProduct(true)
	history(false)
	link, err := service.Start(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := service.Complete(ctx, u.Query().Get("state"), "synthetic-code", "")
	if err != nil || restored.ID != shopA || restored.Status != "connected" || restored.OperationsEnabled || restored.MessagesEnabled || restored.PublicationEnabled || !restored.ReadOnlyProtection {
		t.Fatalf("restore scope/permissions changed: %v", err)
	}
	// A live verified A still exists. A disconnected or unverified (not unbound) B must block the aggregate.
	for _, state := range []struct{ status, mapping string }{{"disconnected", "verified"}, {"connected", "unverified"}} {
		if _, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET status=$2,marketplaces_status=$3 WHERE id=$1", shopB, state.status, state.mapping); err != nil {
			t.Fatal(err)
		}
		finance("", false)
		finance(shopA, true)
	}
	history(true)
	archivedProduct(true)
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	history(true)
	archivedProduct(true)
	var attempts int
	var allocated int64
	if err = db.QueryRow(ctx, "SELECT (SELECT count(*) FROM app.cbt_publication_attempts),last_value FROM app.own_product_number_seq").Scan(&attempts, &allocated); err != nil || attempts != 1 || allocated != 100001 {
		t.Fatalf("unexpected work/renumbering: %d %d %v", attempts, allocated, err)
	}
}
