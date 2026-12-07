package meli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Real HTTP transport against synthetic official responses, and an isolated
// PG17 store/history fixture. No external network or live seller.
func TestWB06PreflightHTTPFamilyEvolution(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mode         string
		selected     string
		wantMembers  int
		wantHistory  int
		wantReads    int32
		wantErr      error
		remoteStatus int
	}{
		{name: "added SKU", mode: "grow", selected: "MLB11", wantMembers: 3, wantReads: 2},
		{name: "removed last SKU", mode: "shrinkLast", selected: "MLB11", wantMembers: 1, wantHistory: 1, wantReads: 2},
		{name: "removed first SKU", mode: "shrinkFirst", selected: "MLB12", wantMembers: 1, wantHistory: 1, wantReads: 2},
		{name: "one bounded reread", mode: "retry", selected: "MLB11", wantMembers: 3, wantReads: 4},
		{name: "unstable snapshot", mode: "unstable", selected: "MLB11", wantReads: 4, wantErr: ErrImportHistoryRequired},
		{name: "missing historical member proof", mode: "unproven", selected: "MLB11", wantReads: 2, wantErr: ErrImportMigrationPending},
		{name: "foreign historical family", mode: "foreign", selected: "MLB11", wantReads: 2, wantErr: ErrImportMigrationPending},
		{name: "authorization changes during history", mode: "auth", selected: "MLB11", wantReads: 2, wantErr: ErrListingAuthorizationChanged},
		{name: "migration not started", mode: "notStarted", selected: "MLB11", wantMembers: 2, wantReads: 1},
		{name: "history exceeds synchronous lower bound", mode: "historyOverflow", selected: "MLB11", wantReads: 1, wantErr: ErrImportHistoryBatchRequired},
		{name: "batch completes over 200 GETs", mode: "batchNotStarted", selected: "MLB11", wantMembers: 2, wantReads: 1},
		{name: "migration 400", selected: "MLB11", wantReads: 1, remoteStatus: 400},
		{name: "migration 401", selected: "MLB11", wantReads: 1, remoteStatus: 401},
		{name: "migration 404", selected: "MLB11", wantReads: 1, remoteStatus: 404},
		{name: "migration 429", selected: "MLB11", wantReads: 1, remoteStatus: 429},
		{name: "worker independently reconciles large history", mode: "workerGrow", selected: "MLB11"},
		{name: "worker records negative observation only", mode: "workerNegative", selected: "MLB11"},
		{name: "worker preserves 429 cooldown", mode: "worker429", selected: "MLB11"},
		{name: "worker records identity conflict", mode: "workerConflict", selected: "MLB11"},
		{name: "worker rejects changed authorization", mode: "workerAuth", selected: "MLB11"},
		{name: "worker rolls back when lease expires", mode: "workerLeaseLost", selected: "MLB11"},
		{name: "worker progresses over cumulative 200 GETs", mode: "workerManyNegative", selected: "MLB11"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db, owner, store := setupRefreshTest(t)
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			t.Cleanup(func() {
				c, stop := context.WithTimeout(context.Background(), 5*time.Second)
				defer stop()
				if _, err := db.Exec(c, `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, owner); err != nil {
					t.Error(err)
				}
			})
			var merchant string
			if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
				t.Fatal(err)
			}
			legacy := wb06LegacySource(owner, merchant, "CBT90", "MLB90")
			var added time.Time
			create := func(ctx context.Context, tx pgx.Tx, id string) error {
				return tx.QueryRow(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title,revision)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLB','https://example.invalid/history/'||$2::uuid::text,'source','edited',7) RETURNING created_at`, owner, id).Scan(&added)
			}
			first, err := s.commitImportIdentity(ctx, owner, store, legacy, nil, create)
			if err != nil || !first.created {
				t.Fatalf("seed history: %+v %v", first, err)
			}
			if tc.mode == "historyOverflow" || tc.mode == "batchNotStarted" {
				for i := 0; i < maxImportSourceCalls/2-1; i++ {
					root := fmt.Sprintf("CBT%d", 1000+i)
					alias := fmt.Sprintf("MLB%d", 1000+i)
					seed, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, root, alias), nil, create)
					if err != nil || !seed.created {
						t.Fatalf("seed additional root %s: %+v %v", root, seed, err)
					}
				}
			}
			if tc.mode == "workerGrow" || tc.mode == "workerManyNegative" {
				for i := 0; i < 100; i++ {
					root, alias := fmt.Sprintf("CBT90%03d", i), fmt.Sprintf("MLB90%03d", i)
					if _, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, root, alias), nil, create); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.mode == "worker429" {
				if _, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, "CBT99", "MLB99"), nil, create); err != nil {
					t.Fatal(err)
				}
			}
			if tc.mode == "workerConflict" {
				other, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, "CBT99", "MLB99"), nil, create)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(ctx, `INSERT INTO app.meli_import_identities
 (owner_user_id,merchant_id,identity_kind,identity_value,own_product_id) VALUES ($1::uuid,$2,'family','500',$3::uuid)`,
					owner, merchant, other.productID); err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasPrefix(tc.mode, "worker") {
				if err := s.seedImportRootChecks(ctx, owner, store); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET next_check_at=clock_timestamp()-interval '1 minute'
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id='CBT90'`, owner, merchant); err != nil {
					t.Fatal(err)
				}
			}
			var reads, calls, migrationCalls atomic.Int32
			removed := func(n string) bool {
				return (tc.mode == "shrinkFirst" && n == "1") ||
					((tc.mode == "shrinkLast" || tc.mode == "unproven" || tc.mode == "foreign") && n == "2")
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
					t.Error("unexpected preflight request")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				path := r.URL.Path
				switch path {
				case "/marketplace/items/MLB90":
					fmt.Fprint(w, `{"id":"MLB90","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT90","status":"closed"}`)
				case "/marketplace/items/CBT90":
					fmt.Fprintf(w, `{"id":"CBT90","site_id":"CBT","seller_id":%s,"status":"closed","variations":[{"id":9007199254740993},{"id":9007199254740994}]}`, merchant)
				case "/marketplace/items/CBT90/migration_live_listing":
					migrationCalls.Add(1)
					if tc.mode == "worker429" {
						w.Header().Set("Retry-After", "600")
						w.WriteHeader(http.StatusTooManyRequests)
						fmt.Fprint(w, `{}`)
						return
					}
					if tc.remoteStatus != 0 {
						if tc.remoteStatus == 429 {
							w.Header().Set("Retry-After", "0")
						}
						w.WriteHeader(tc.remoteStatus)
						fmt.Fprint(w, `{}`)
						return
					}
					if tc.mode == "workerLeaseLost" {
						if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET lease_until=clock_timestamp()-interval '1 second'
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id='CBT90'`, owner, merchant); err != nil {
							t.Error(err)
						}
					}
					if tc.mode == "auth" || tc.mode == "workerAuth" {
						if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=marketplaces || '[{"user_id":987655,"site_id":"MLM","logistic_type":"remote"}]'::jsonb WHERE id=$1::uuid`, store); err != nil {
							t.Error(err)
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
					}
					if tc.mode == "notStarted" || tc.mode == "batchNotStarted" || tc.mode == "workerNegative" || tc.mode == "workerManyNegative" {
						fmt.Fprint(w, `{"item_id":"CBT90","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`)
						return
					}
					fmt.Fprint(w, `{"item_id":"CBT90","site_id":"CBT","migration_completed":"2026-04-20T20:16:14Z","activation_completed":"2026-04-20T20:16:14Z","new_items":[{"variation_id":9007199254740993,"new_item_id":"CBT11","new_user_product_id":"U1","migration_status":"completed","migration_completed":"2026-04-20T20:16:14Z"},{"variation_id":9007199254740994,"new_item_id":"CBT12","new_user_product_id":"U2","migration_status":"completed","migration_completed":"2026-04-20T20:16:14Z"}]}`)
				case "/sites/CBT/user-products-families/500":
					n := reads.Add(1)
					members := `["U1","U2"]`
					switch {
					case tc.mode == "grow", tc.mode == "workerGrow", tc.mode == "retry" && n > 1, tc.mode == "unstable" && n%2 == 0:
						members = `["U1","U2","U3"]`
					case removed("1"):
						members = `["U2"]`
					case removed("2"):
						members = `["U1"]`
					}
					fmt.Fprintf(w, `{"family_id":500,"user_id":%s,"user_products_ids":%s}`, merchant, members)
				default:
					if tc.mode == "workerManyNegative" {
						for i := 0; i < 100; i++ {
							root := fmt.Sprintf("CBT90%03d", i)
							switch path {
							case "/marketplace/items/" + root:
								fmt.Fprintf(w, `{"id":%q,"site_id":"CBT","seller_id":%s,"status":"active"}`, root, merchant)
								return
							case "/marketplace/items/" + root + "/migration_live_listing":
								migrationCalls.Add(1)
								fmt.Fprintf(w, `{"item_id":%q,"site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`, root)
								return
							}
						}
					}
					if tc.mode == "batchNotStarted" {
						for i := 0; i < maxImportSourceCalls/2; i++ {
							root := fmt.Sprintf("CBT%d", 1000+i)
							if i == maxImportSourceCalls/2-1 {
								root = "CBT9999"
							}
							switch path {
							case "/marketplace/items/" + root:
								fmt.Fprintf(w, `{"id":%q,"site_id":"CBT","seller_id":%s,"status":"active"}`, root, merchant)
								return
							case "/marketplace/items/" + root + "/migration_live_listing":
								migrationCalls.Add(1)
								fmt.Fprintf(w, `{"item_id":%q,"site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`, root)
								return
							}
						}
					}
					for _, n := range []string{"1", "2", "3"} {
						switch path {
						case "/marketplace/items/MLB1" + n:
							fmt.Fprintf(w, `{"id":"MLB1%s","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT1%s","user_product_id":"MLBU1%s","siteless_user_product_id":"U%s"}`, n, n, n, n)
							return
						case "/marketplace/items/CBT1" + n:
							if removed(n) {
								hint := fmt.Sprintf(`,"siteless_user_product_id":"U%s"`, n)
								if tc.mode == "unproven" {
									hint = ""
								}
								fmt.Fprintf(w, `{"id":"CBT1%s","site_id":"CBT","seller_id":%s,"status":"closed"%s,"marketplace_items":[]}`, n, merchant, hint)
								return
							}
							fmt.Fprintf(w, `{"id":"CBT1%s","site_id":"CBT","seller_id":%s,"status":"active","siteless_user_product_id":"U%s","marketplace_items":[{"item_id":"MLB1%s","site_id":"MLB","logistic_type":"remote"}]}`, n, merchant, n, n)
							return
						case "/user-products/U" + n:
							family := "500"
							if tc.mode == "foreign" && removed(n) {
								family = "501"
							}
							fmt.Fprintf(w, `{"id":"U%s","user_id":%s,"family_id":%s}`, n, merchant, family)
							return
						case "/user-products/MLBU1" + n:
							fmt.Fprintf(w, `{"id":"MLBU1%s","user_id":987654,"family_id":600}`, n)
							return
						case "/marketplace/user-products/U" + n + "/mapping":
							fmt.Fprintf(w, `[{"item_id":"CBT1%s","owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U%s","site_items":[{"item_id":"MLB1%s","site_id":"MLB","logistic_type":"remote"}]}]`, n, merchant, n, n)
							return
						case "/marketplace/items/CBT1" + n + "/description":
							fmt.Fprint(w, `{"plain_text":"source"}`)
							return
						}
					}
					t.Errorf("unexpected preflight path %s", path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			s.apiURL = server.URL
			s.client = server.Client()
			s.importSourceRequests.interval = time.Nanosecond
			scope := ListingScope{Site: "MLB", Logistic: "remote"}
			if p, err := s.prepareImportIdentity(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "fulfillment"}, tc.selected); !errors.Is(err, ErrSiteNotAuthorized) || p != nil || calls.Load() != 0 {
				t.Fatalf("unauthorized scope reached HTTP: %v calls=%d", err, calls.Load())
			}
			if tc.mode == "workerManyNegative" {
				processed := 0
				for pass := 0; pass < 15; pass++ {
					// New Service instance for each pass, same persistent DB.
					next, err := NewService(db, s.cfg)
					if err != nil {
						t.Fatal(err)
					}
					next.apiURL, next.client = server.URL, server.Client()
					next.importSourceRequests.interval = time.Nanosecond
					n, err := next.reconcileImportRootBatch(ctx, owner, store, scope)
					if err != nil || n > maxImportRootPass {
						t.Fatalf("pass %d: %d %v", pass, n, err)
					}
					processed += n
					if n == 0 {
						break
					}
				}
				var count int
				if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_import_root_checks
 WHERE owner_user_id=$1::uuid AND state='not_started'`, owner).Scan(&count); err != nil || count != 101 || processed != 101 || calls.Load() != 202 {
					t.Fatalf("multi-window progress: observations=%d processed=%d GET=%d err=%v", count, processed, calls.Load(), err)
				}
				// Negative scheduling observations never authorize importing.
				if _, err := s.commitImportIdentity(ctx, owner, store, wb06UPSource(owner, merchant, "500"), nil, create); !errors.Is(err, ErrImportHistoryBatchRequired) {
					t.Fatalf("negative observations bypassed proof: %v", err)
				}
				return
			}
			if strings.HasPrefix(tc.mode, "worker") {
				worked, err := s.reconcileImportRootOnce(ctx, owner, store, scope)
				if !worked {
					t.Fatalf("worker did not claim root: %v", err)
				}
				var state, reason string
				var deferred bool
				if e := db.QueryRow(ctx, `SELECT state,last_error,next_check_at>clock_timestamp()+interval '500 seconds'
 FROM app.meli_import_root_checks WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id='CBT90'`, owner, merchant).Scan(&state, &reason, &deferred); e != nil {
					t.Fatal(e)
				}
				var familyCount int
				if e := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_import_identities WHERE own_product_id=$1::uuid AND identity_kind='family'`, first.productID).Scan(&familyCount); e != nil {
					t.Fatal(e)
				}
				switch tc.mode {
				case "workerGrow":
					if err != nil || state != "migrated" || familyCount != 1 || calls.Load() >= maxImportSourceCalls || migrationCalls.Load() != 1 {
						t.Fatalf("independent reconciliation: %s family=%d calls=%d err=%v", state, familyCount, calls.Load(), err)
					}
					var unresolved int
					if e := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_import_root_checks WHERE owner_user_id=$1::uuid AND state='pending'`, owner).Scan(&unresolved); e != nil || unresolved != 100 {
						t.Fatalf("unrelated roots altered: %d %v", unresolved, e)
					}
				case "workerNegative":
					if err != nil || state != "not_started" || familyCount != 0 || calls.Load() != 2 {
						t.Fatalf("negative observation: %s family=%d calls=%d err=%v", state, familyCount, calls.Load(), err)
					}
				case "worker429":
					var remote ListingPlatformError
					if !errors.As(err, &remote) || int(remote) != 429 || state != "pending" || reason != "rate_limited" || !deferred || familyCount != 0 {
						t.Fatalf("rate limit not persisted: %s %s %v", state, reason, err)
					}
					next, e := NewService(db, s.cfg)
					if e != nil {
						t.Fatal(e)
					}
					if other, e := next.claimImportRootCheck(ctx, owner, store); e != nil || other != nil {
						t.Fatalf("merchant cooldown lost across Service instances: %+v %v", other, e)
					}
				case "workerLeaseLost":
					if !errors.Is(err, errImportRootLeaseLost) || state != "checking" || familyCount != 0 {
						t.Fatalf("expired lease committed: %s family=%d err=%v", state, familyCount, err)
					}
				case "workerConflict":
					if err != nil || state != "conflict" || reason != "identity_conflict" || familyCount != 0 {
						t.Fatalf("conflict not isolated: %s %s %v", state, reason, err)
					}
				case "workerAuth":
					if !errors.Is(err, ErrListingAuthorizationChanged) || state != "pending" || familyCount != 0 {
						t.Fatalf("changed auth accepted: %s %v", state, err)
					}
				}
				var title string
				var revision int
				if e := db.QueryRow(ctx, `SELECT title,revision FROM app.own_products WHERE id=$1::uuid`, first.productID).Scan(&title, &revision); e != nil || title != "edited" || revision != 7 {
					t.Fatalf("worker modified product: %q %d %v", title, revision, e)
				}
				return
			}
			prepare := s.prepareImportIdentity
			maxCalls := int32(maxImportSourceCalls)
			if tc.mode == "batchNotStarted" {
				prepare = s.prepareImportIdentityBatch
				maxCalls = maxImportBatchCalls
			}
			p, err := prepare(ctx, owner, store, scope, tc.selected)
			if reads.Load() != tc.wantReads || calls.Load() > maxCalls {
				t.Fatalf("family reads=%d want=%d total GET=%d", reads.Load(), tc.wantReads, calls.Load())
			}
			if tc.remoteStatus != 0 {
				var remote ListingPlatformError
				if p != nil || !errors.As(err, &remote) || int(remote) != tc.remoteStatus || migrationCalls.Load() != 1 {
					t.Fatalf("remote error became evidence: %v candidate=%v", err, p != nil)
				}
				return
			}
			if tc.wantErr != nil {
				if tc.mode == "historyOverflow" && migrationCalls.Load() != 0 {
					t.Fatalf("oversized root set reached historical GETs: %d", migrationCalls.Load())
				}
				if p != nil || !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected %v, got %v candidate=%v", tc.wantErr, err, p != nil)
				}
				return
			}
			if err != nil || p == nil || len(p.source.Variants) != tc.wantMembers {
				t.Fatalf("valid preflight failed: %v candidate=%v", err, p != nil)
			}
			if tc.mode == "batchNotStarted" {
				if calls.Load() <= maxImportSourceCalls || migrationCalls.Load() != maxImportSourceCalls/2 || len(p.checks) != maxImportSourceCalls/2 {
					t.Fatalf("incomplete paged evidence: GET=%d migrations=%d checks=%d", calls.Load(), migrationCalls.Load(), len(p.checks))
				}
				// A new root between observation and commit invalidates even
				// a complete prior scan. It cannot be ignored as a later page.
				extra, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, "CBT9999", "MLB9999"), nil, create)
				if err != nil || !extra.created {
					t.Fatalf("seed concurrent history: %+v %v", extra, err)
				}
				if _, err := s.commitPreparedImportIdentity(ctx, p, create); !errors.Is(err, ErrImportHistoryRequired) {
					t.Fatalf("changed root set accepted: %v", err)
				}
				p, err = prepare(ctx, owner, store, scope, tc.selected)
				if err != nil || p == nil || len(p.checks) != maxImportSourceCalls/2+1 {
					t.Fatalf("fresh batch failed: %v", err)
				}
				result, err := s.commitPreparedImportIdentity(ctx, p, create)
				if err != nil || !result.created || result.productID == first.productID {
					t.Fatalf("batch did not create selected identity: %+v %v", result, err)
				}
				roots, err := unresolvedImportRootsBatch(ctx, db, owner, merchant)
				if err != nil || len(roots) != maxImportSourceCalls/2+1 {
					t.Fatalf("not-started roots incorrectly resolved: %d %v", len(roots), err)
				}
				return
			}
			check := p.checks["CBT90"]
			if tc.mode == "notStarted" {
				if !check.notStarted || check.migrated != nil {
					t.Fatal("missing explicit not-started evidence")
				}
				return
			}
			if check.migrated == nil || check.notStarted || len(check.migrated.HistoricalMembers) != tc.wantHistory ||
				len(check.migrated.Variants) != tc.wantMembers {
				t.Fatalf("bad historical evidence: %+v", check)
			}
			if tc.mode == "retry" && migrationCalls.Load() != 2 {
				t.Fatalf("reread did not repeat history: %d", migrationCalls.Load())
			}
			// The old entry must resolve identically, even when its first
			// mapped SKU has closed. Do not modify current SKU membership.
			if tc.mode != "retry" {
				old, err := s.prepareImportIdentity(ctx, owner, store, scope, "MLB90")
				if err != nil || old == nil || !reflect.DeepEqual(old.source.Variants, p.source.Variants) ||
					len(old.source.HistoricalMembers) != tc.wantHistory {
					t.Fatalf("old entry differs from direct current read: %v", err)
				}
			}
			result, err := s.commitPreparedImportIdentity(ctx, p, nil)
			if err != nil || result.created || result.productID != first.productID {
				t.Fatalf("verified migration did not reuse existing product: %+v %v", result, err)
			}
			var title string
			var revision int
			var actualAdded time.Time
			if err := db.QueryRow(ctx, `SELECT title,revision,created_at FROM app.own_products WHERE id=$1::uuid`, first.productID).Scan(&title, &revision, &actualAdded); err != nil || title != "edited" || revision != 7 || !actualAdded.Equal(added) {
				t.Fatalf("existing product modified: %q %d %v", title, revision, err)
			}
			var members int
			if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_import_identities WHERE own_product_id=$1::uuid AND identity_kind='siteless'`, first.productID).Scan(&members); err != nil || members != tc.wantMembers+tc.wantHistory {
				t.Fatalf("historical identity not retained: %d %v", members, err)
			}
			// Reverse entry order after the canonical claim exists. It must
			// not create another OwnProduct or mutate its timestamp.
			if !strings.HasPrefix(tc.mode, "retry") {
				old, err := s.prepareImportIdentity(ctx, owner, store, scope, "MLB90")
				if err != nil {
					t.Fatal(err)
				}
				repeated, err := s.commitPreparedImportIdentity(ctx, old, nil)
				if err != nil || repeated.created || repeated.productID != first.productID {
					t.Fatalf("old entry repeated: %+v %v", repeated, err)
				}
			}
		})
	}
}
