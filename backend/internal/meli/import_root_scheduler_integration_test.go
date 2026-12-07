package meli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWB06RootSchedulerLifecycle(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(c, `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, owner); err != nil {
			t.Error(err)
		}
	})
	if err := s.CheckImportRootWorkerSchema(ctx); err != nil {
		t.Fatal(err)
	}
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLB','https://example.invalid/'||$2::uuid::text,'source','edited')`, owner, id)
		return err
	}
	for _, root := range []string{"90", "91"} {
		if _, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, "CBT"+root, "MLB"+root), nil, create); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected scheduler request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if calls.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return
		}
		switch r.URL.Path {
		case "/marketplace/items/CBT90", "/marketplace/items/CBT91":
			fmt.Fprintf(w, `{"id":%q,"site_id":"CBT","seller_id":%s,"status":"active"}`, r.URL.Path[len("/marketplace/items/"):], merchant)
		case "/marketplace/items/CBT90/migration_live_listing":
			fmt.Fprint(w, `{"item_id":"CBT90","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`)
		case "/marketplace/items/CBT91/migration_live_listing":
			fmt.Fprint(w, `{"item_id":"CBT91","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`)
		default:
			t.Errorf("unexpected scheduler path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.apiURL, s.client = server.URL, server.Client()
	s.importSourceRequests.interval = time.Nanosecond
	workerCtx, stopWorker := context.WithCancel(ctx)
	defer stopWorker()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.RunImportRootWorker(workerCtx, log.New(io.Discard, "", 0))
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("scheduler did not discover existing Legacy root")
	}
	other, err := NewService(db, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	other.apiURL, other.client = server.URL, server.Client()
	other.importSourceRequests.interval = time.Nanosecond
	var activeRoot string
	var generation int64
	if err := db.QueryRow(ctx, `SELECT root_item_id,lease_generation FROM app.meli_import_root_checks
 WHERE owner_user_id=$1::uuid AND state='checking'`, owner).Scan(&activeRoot, &generation); err != nil {
		t.Fatal(err)
	}
	if lease, err := other.claimImportRootCheck(ctx, owner, store); err != nil || lease != nil {
		t.Fatalf("same merchant admitted another live root: %+v %v", lease, err)
	}
	stopWorker()
	select {
	case <-done:
	case <-time.After(7 * time.Second):
		t.Fatal("scheduler failed to exit after cancellation")
	}
	var state, reason string
	var released bool
	if err := db.QueryRow(ctx, `SELECT state,last_error,lease_until IS NULL FROM app.meli_import_root_checks
 WHERE owner_user_id=$1::uuid AND root_item_id=$2`, owner, activeRoot).Scan(&state, &reason, &released); err != nil ||
		state != "pending" || reason != "interrupted" || !released {
		t.Fatalf("shutdown did not release active lease: %s %s %v %v", state, reason, released, err)
	}
	// Make the interrupted root due deterministically; simulate a fresh
	// service after restart without retaining any in-memory request state.
	if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET next_check_at=clock_timestamp()-interval '1 minute'
 WHERE owner_user_id=$1::uuid AND root_item_id=$2`, owner, activeRoot); err != nil {
		t.Fatal(err)
	}
	if worked, err := other.runImportRootWorkerStep(ctx); err != nil || !worked {
		t.Fatalf("resume step: %t %v", worked, err)
	}
	var recoveredGeneration int64
	if err := db.QueryRow(ctx, `SELECT state,lease_generation FROM app.meli_import_root_checks
 WHERE owner_user_id=$1::uuid AND root_item_id=$2`, owner, activeRoot).Scan(&state, &recoveredGeneration); err != nil ||
		state != "not_started" || recoveredGeneration != generation+1 {
		t.Fatalf("fresh evidence not recorded: %s %d %v", state, recoveredGeneration, err)
	}
	// The remaining root is due; revoked authorization must prevent HTTP.
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status='reauth_required' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	if worked, err := other.runImportRootWorkerStep(ctx); err != nil || worked || calls.Load() != before {
		t.Fatalf("revoked store reached provider: %t %v", worked, err)
	}
	var products, families int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid),
 (SELECT count(*) FROM app.meli_import_identities WHERE owner_user_id=$1::uuid AND identity_kind='family')`, owner).Scan(&products, &families); err != nil ||
		products != 2 || families != 0 {
		t.Fatalf("scheduler created products or negative identity: %d %d %v", products, families, err)
	}
}

func TestWB06RootPreferredScope(t *testing.T) {
	row := tokenSnapshot{status: "connected", marketsStatus: "verified",
		marketsJSON: []byte(`[{"site_id":"MLM","logistic_type":"remote","user_id":987654},{"site_id":"MLB","logistic_type":"remote","user_id":987655},{"site_id":"MLB","logistic_type":"remote","user_id":987656}]`)}
	scope, err := importRootPreferredScope(row)
	if err != nil || scope != (ListingScope{Site: "MLM", Logistic: "remote"}) {
		t.Fatalf("ambiguous site selected: %+v %v", scope, err)
	}
	row.marketsJSON = []byte(`[{"site_id":"MLB","logistic_type":"remote","user_id":987655},{"site_id":"MLB","logistic_type":"remote","user_id":987656}]`)
	if _, err := importRootPreferredScope(row); !errors.Is(err, ErrSiteNotAuthorized) {
		t.Fatalf("ambiguous markets accepted: %v", err)
	}
}
