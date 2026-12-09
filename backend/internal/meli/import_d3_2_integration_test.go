package meli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// This fixture deliberately uses the pre-D3.2 v1 wire field names and
// literal ordered successful GETs, not the current checkpoint encoder.
func wb06D32OldCheckpoint(t *testing.T, row tokenSnapshot, owner, store, child, item string, scope ListingScope, version int, reads []importSegmentRead) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"Version": version, "Owner": owner, "Store": store, "Merchant": row.sellerID,
		"Child": child, "Item": item, "Scope": scope,
		"Started": time.Now().Add(-time.Minute), "Expires": row.expires, "RetryUntil": time.Time{},
		"AccessHash": sha256.Sum256(row.accessCipher), "MarketsHash": sha256.Sum256(row.marketsJSON),
		"Reads": reads,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func wb06D32Fixture(merchant string) map[string]string {
	fixtures := map[string]string{}
	fixtures["/marketplace/items/MLB90?include_attributes=all"] = `{"id":"MLB90","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT90","title":"Old product","permalink":"https://produto.mercadolivre.com.br/MLB90"}`
	fixtures["/marketplace/items/CBT90?include_attributes=all"] = fmt.Sprintf(`{"id":"CBT90","site_id":"CBT","seller_id":%s,"category_id":"CBT123","variations":[{"id":10},{"id":20}]}`, merchant)
	fixtures["/marketplace/items/CBT90/migration_live_listing"] = `{"item_id":"CBT90","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`
	fixtures["/items/CBT90/marketplace_items"] = `{"item_id":"CBT90","marketplace_items":[{"item_id":"MLB90","site_id":"MLB"}]}`
	fixtures["/marketplace/items/CBT90/description?logistic_type=remote&site_id=MLB"] = `{"plain_text":"Old description"}`
	fixtures["/sites/CBT/user-products-families/500"] = fmt.Sprintf(`{"family_id":500,"user_id":%s,"user_products_ids":["U2","U1"]}`, merchant)
	for _, n := range []string{"1", "2"} {
		fixtures["/marketplace/items/CBT"+n+"?include_attributes=all"] = fmt.Sprintf(`{"id":"CBT%s","site_id":"CBT","seller_id":%s,"siteless_user_product_id":"U%s","category_id":"CBT123","marketplace_items":[{"item_id":"MLB%s","site_id":"MLB","logistic_type":"remote"}]}`, n, merchant, n, n)
		fixtures["/marketplace/items/MLB"+n+"?include_attributes=all"] = fmt.Sprintf(`{"id":"MLB%s","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT%s","user_product_id":"MLBU%s","siteless_user_product_id":"U%s","title":"New product","permalink":"https://produto.mercadolivre.com.br/MLB%s"}`, n, n, n, n, n)
		fixtures["/user-products/U"+n] = fmt.Sprintf(`{"id":"U%s","user_id":%s,"family_id":500,"category_id":"CBT123","attributes":[{"id":"COLOR","value_name":"Color %s"}]}`, n, merchant, n)
		fixtures["/user-products/MLBU"+n] = fmt.Sprintf(`{"id":"MLBU%s","user_id":987654,"family_id":601}`, n)
		fixtures["/marketplace/user-products/U"+n+"/mapping"] = fmt.Sprintf(`[{"item_id":"CBT%s","owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U%s","site_items":[{"item_id":"MLB%s","site_id":"MLB","logistic_type":"remote"}]}]`, n, merchant, n, n)
		fixtures["/marketplace/items/CBT"+n+"/description?logistic_type=remote&site_id=MLB"] = `{"plain_text":"New description"}`
	}
	return fixtures
}

func wb06D32Reads(t *testing.T, fixtures map[string]string, paths ...string) []importSegmentRead {
	t.Helper()
	reads := make([]importSegmentRead, 0, len(paths))
	for _, path := range paths {
		body, ok := fixtures[path]
		if !ok || !json.Valid([]byte(body)) {
			t.Fatalf("invalid v1 fixture %s", path)
		}
		reads = append(reads, importSegmentRead{Path: path, Body: json.RawMessage(body)})
	}
	return reads
}

func TestWB06D32UPTINWaitPersistence(t *testing.T) {
	for _, mode := range []string{"completes", "deadline_after_wait", "other_400", "long_wait", "aged_task", "expired_reclaim", "rate_limited_after_wait", "transient_after_wait"} {
		t.Run(mode, func(t *testing.T) {
			s, db, owner, store := setupRefreshTest(t)
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			t.Cleanup(func() {
				c, stop := context.WithTimeout(context.Background(), 5*time.Second)
				defer stop()
				for _, sql := range []string{
					"DELETE FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid",
					"DELETE FROM app.own_products WHERE owner_user_id=$1::uuid",
				} {
					if _, err := db.Exec(c, sql, owner); err != nil {
						t.Error(err)
					}
				}
			})
			if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
				t.Fatal(err)
			}
			scope := ListingScope{Site: "MLB", Logistic: "remote"}
			row, child, err := s.listingScope(ctx, owner, store, scope)
			if err != nil {
				t.Fatal(err)
			}
			fixtures := wb06D32Fixture(row.sellerID)
			const migrationPath = "/marketplace/items/CBT90/migration_live_listing"
			const completedMigration = `{"item_id":"CBT90","site_id":"CBT","migration_completed":"2026-04-20T20:16:14Z","activation_completed":"2026-04-20T20:16:14Z","new_items":[{"variation_id":10,"new_item_id":"CBT1","new_user_product_id":"U1","migration_status":"completed","migration_completed":"2026-04-20T20:16:14Z"},{"variation_id":20,"new_item_id":"CBT2","new_user_product_id":"U2","migration_status":"completed","migration_completed":"2026-04-20T20:16:14Z"}]}`
			var calls, migrationCalls, legacyReads atomic.Int32
			var completed atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				if req.Method != http.MethodGet || req.Header.Get("Authorization") != "Bearer synthetic_old_access" {
					t.Error("unexpected provider request")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				path := req.URL.RequestURI()
				if path == migrationPath {
					n := migrationCalls.Add(1)
					if completed.Load() {
						fmt.Fprint(w, completedMigration)
						return
					}
					if mode == "long_wait" {
						w.Header().Set("Retry-After", "999999999999999999999999")
					} else if n == 1 {
						if mode == "rate_limited_after_wait" {
							w.Header().Set("Retry-After", "60")
						} else {
							w.Header().Set("Retry-After", "120")
						}
					} else if mode == "rate_limited_after_wait" {
						w.Header().Set("Retry-After", "120")
						w.WriteHeader(http.StatusTooManyRequests)
						return
					} else if mode == "transient_after_wait" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					} else {
						w.Header().Set("Retry-After", "5")
					}
					w.WriteHeader(http.StatusBadRequest)
					if mode == "other_400" {
						fmt.Fprint(w, `{"message":"Other bad request"}`)
					} else {
						fmt.Fprint(w, `{"message":"The item variations are not migrated yet"}`)
					}
					return
				}
				if path == "/items/CBT90/marketplace_items" || strings.Contains(path, "/CBT90/description") {
					legacyReads.Add(1)
				}
				body, ok := fixtures[path]
				if !ok {
					t.Errorf("unexpected provider path %s", path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			newService := func() *Service {
				t.Helper()
				next, err := NewService(db, s.cfg)
				if err != nil {
					t.Fatal(err)
				}
				next.apiURL, next.client = server.URL, server.Client()
				next.importSourceRequests.interval = time.Nanosecond
				return next
			}
			s = newService()
			task, err := s.enqueueCopyTask(ctx, owner, store, "aa000000-0000-4000-8000-000000000021", scope, "MLB90")
			if err != nil {
				t.Fatal(err)
			}
			// Old successful Legacy evidence is present before migration
			// begins. An anchor read must observe the new pending response.
			old := wb06D32OldCheckpoint(t, row, owner, store, child, "MLB90", scope, 1, wb06D32Reads(t, fixtures,
				"/marketplace/items/MLB90?include_attributes=all",
				"/marketplace/items/CBT90?include_attributes=all",
				migrationPath, "/items/CBT90/marketplace_items"))
			if _, err := db.Exec(ctx, `UPDATE app.meli_copy_tasks SET checkpoint=$2 WHERE id=$1::uuid`, task.ID, old); err != nil {
				t.Fatal(err)
			}
			// Existing genuine failures survive normal migration polling.
			initialFailures := 0
			if mode == "completes" {
				initialFailures = 2
				if _, err := db.Exec(ctx, "UPDATE app.meli_copy_tasks SET failures=$2 WHERE id=$1::uuid", task.ID, initialFailures); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "aged_task" || mode == "rate_limited_after_wait" {
				age := "23 hours 59 minutes"
				if mode == "rate_limited_after_wait" {
					age = "23 hours 58 minutes"
				}
				if _, err := db.Exec(ctx, `UPDATE app.meli_copy_tasks SET created_at=clock_timestamp()-$2::interval WHERE id=$1::uuid`, task.ID, age); err != nil {
					t.Fatal(err)
				}
			}
			advance := func() {
				t.Helper()
				if _, err := db.Exec(ctx, `UPDATE app.meli_copy_tasks SET next_due_at=clock_timestamp()-interval '1 second' WHERE id=$1::uuid`, task.ID); err != nil {
					t.Fatal(err)
				}
			}
			for attempt := 1; attempt <= 8; attempt++ {
				var beforeStep time.Time
				if err := db.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&beforeStep); err != nil {
					t.Fatal(err)
				}
				worked, cause := s.runCopyTaskStep(ctx)
				_, waiting := importMigrationWaitDelay(cause, time.Now())
				var remote ListingPlatformError
				wantRateLimit := mode == "rate_limited_after_wait" && attempt == 2
				wantTransient := mode == "transient_after_wait" && attempt > 1
				wantMigrationWait := mode != "other_400" && !wantRateLimit && !wantTransient
				if !worked || waiting != wantMigrationWait ||
					(mode == "other_400" && (!errors.As(cause, &remote) || int(remote) != 400)) ||
					(wantRateLimit && (!errors.As(cause, &remote) || int(remote) != http.StatusTooManyRequests)) ||
					(wantTransient && (!errors.As(cause, &remote) || int(remote) != http.StatusServiceUnavailable)) {
					t.Fatalf("attempt %d: worked=%t cause=%v", attempt, worked, cause)
				}
				var state, code string
				var failures, attempts, products int
				var cleared, released, finished, deferred bool
				minimum := 60
				if wantMigrationWait {
					// Independent expected schedule, not the implementation helper.
					minimum = []int{60, 120, 240, 480, 900, 1800, 1800, 1800}[attempt-1]
					if attempt == 1 && mode != "rate_limited_after_wait" {
						minimum = 120
					}
				}
				if err := db.QueryRow(ctx, `SELECT state,error_code,failures,attempts,checkpoint IS NULL,
 lease_token IS NULL AND lease_until IS NULL,finished_at IS NOT NULL,
 next_due_at>=$4::timestamptz+$3*interval '1 second',
 (SELECT count(*) FROM app.own_products WHERE owner_user_id=$2::uuid)
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, task.ID, owner, minimum, beforeStep).Scan(&state, &code, &failures, &attempts, &cleared, &released, &finished, &deferred, &products); err != nil {
					t.Fatal(err)
				}
				wantState, wantCode := "retry_wait", "uptin_migrating"
				wantFailures := initialFailures
				if wantTransient {
					wantFailures += attempt - 1
					if wantFailures == maxCopyFailures {
						wantState, wantCode = "needs_review", "retry_exhausted"
					}
				} else if mode == "other_400" {
					wantState, wantCode, wantFailures = "needs_review", "source_review", 1
				} else if mode == "long_wait" || mode == "aged_task" || wantRateLimit ||
					(mode == "deadline_after_wait" && attempt == 8) {
					wantState, wantCode = "needs_review", "uptin_migration_deadline"
				}
				if state != wantState || code != wantCode || failures != wantFailures || attempts != attempt ||
					(!wantTransient || wantState == "needs_review") && !cleared || !released || finished != (wantState == "needs_review") ||
					(wantState == "retry_wait" && !deferred) || products != 0 || legacyReads.Load() != 0 {
					t.Fatalf("attempt=%d state=%s code=%s failures=%d attempts=%d clear=%t release=%t finished=%t deferred=%t products=%d legacy=%d",
						attempt, state, code, failures, attempts, cleared, released, finished, deferred, products, legacyReads.Load())
				}
				s = newService()
				before := calls.Load()
				if worked, err := s.runCopyTaskStep(ctx); worked || err != nil || calls.Load() != before {
					t.Fatalf("early or terminal reclaim: worked=%t err=%v", worked, err)
				}
				if wantState == "needs_review" {
					return
				}
				advance()
				if mode == "expired_reclaim" {
					if _, err := db.Exec(ctx, `UPDATE app.meli_copy_tasks SET created_at=clock_timestamp()-interval '25 hours' WHERE id=$1::uuid`, task.ID); err != nil {
						t.Fatal(err)
					}
					if worked, err := s.runCopyTaskStep(ctx); worked || err != nil || calls.Load() != before {
						t.Fatalf("expired wait made provider request: %t %v", worked, err)
					}
					var expired bool
					if err := db.QueryRow(ctx, `SELECT state='needs_review' AND error_code='uptin_migration_deadline'
 AND checkpoint IS NULL AND lease_token IS NULL AND lease_until IS NULL AND finished_at IS NOT NULL AND attempts=1 AND failures=0
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, task.ID).Scan(&expired); err != nil || !expired {
						t.Fatalf("expired wait did not close: %t %v", expired, err)
					}
					return
				}
				if mode == "deadline_after_wait" && attempt == 7 {
					if _, err := db.Exec(ctx, "UPDATE app.meli_copy_tasks SET created_at=clock_timestamp()-interval '23 hours 59 minutes' WHERE id=$1::uuid", task.ID); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "completes" && attempt == 7 {
					completed.Store(true)
					if worked, err := s.runCopyTaskStep(ctx); !worked || err != nil {
						t.Fatalf("completed migration did not recover: %t %v", worked, err)
					}
					var count, variants, identities int
					if err := db.QueryRow(ctx, `SELECT count(*),COALESCE(max(jsonb_array_length(p.listing_fields->'variants')),0),
 (SELECT count(*) FROM app.meli_import_identities WHERE owner_user_id=$2::uuid)
 FROM app.meli_copy_tasks t JOIN app.own_products p ON p.id=t.product_id AND p.owner_user_id=t.owner_user_id
 WHERE t.id=$1::uuid AND t.state='completed' AND t.checkpoint IS NULL AND t.failures=2 AND t.attempts=8`, task.ID, owner).Scan(&count, &variants, &identities); err != nil || count != 1 || variants != 2 || identities != 0 || legacyReads.Load() != 0 {
						t.Fatalf("migration recovery count=%d variants=%d identities=%d legacy=%d err=%v", count, variants, identities, legacyReads.Load(), err)
					}
					before = calls.Load()
					if worked, err := s.runCopyTaskStep(ctx); worked || err != nil || calls.Load() != before {
						t.Fatalf("completed task reclaimed: %t %v", worked, err)
					}
					return
				}
			}
			t.Fatal("bounded migration retry never closed")
		})
	}
}

func TestWB06D32V1CheckpointReplay(t *testing.T) {
	for _, mode := range []string{"legacy", "up", "unknown_version", "wrong_order", "missing_version", "missing_access", "missing_markets", "missing_started", "wrong_access", "empty", "null"} {
		t.Run(mode, func(t *testing.T) {
			s, db, owner, store := setupRefreshTest(t)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
				t.Fatal(err)
			}
			scope := ListingScope{Site: "MLB", Logistic: "remote"}
			row, child, err := s.listingScope(ctx, owner, store, scope)
			if err != nil {
				t.Fatal(err)
			}
			fixtures := wb06D32Fixture(row.sellerID)
			item, model, key := "MLB90", "legacy", "CBT90"
			paths := []string{
				"/marketplace/items/MLB90?include_attributes=all",
				"/marketplace/items/CBT90?include_attributes=all",
				"/marketplace/items/CBT90/migration_live_listing",
				"/items/CBT90/marketplace_items",
			}
			if mode == "up" {
				item, model, key = "MLB1", "up", "500"
				paths = []string{
					"/marketplace/items/MLB1?include_attributes=all",
					"/marketplace/items/CBT1?include_attributes=all",
					"/user-products/U1",
					"/sites/CBT/user-products-families/500",
					"/marketplace/user-products/U1/mapping",
					"/user-products/MLBU1",
				}
			}
			if mode == "wrong_order" {
				paths[0], paths[1] = paths[1], paths[0]
			}
			version := 1
			if mode == "unknown_version" {
				version = 999
			}
			raw := wb06D32OldCheckpoint(t, row, owner, store, child, item, scope, version, wb06D32Reads(t, fixtures, paths...))
			switch mode {
			case "empty":
				raw = []byte(`{}`)
			case "null":
				raw = []byte(`null`)
			case "missing_version", "missing_access", "missing_markets", "missing_started", "wrong_access":
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(raw, &fields); err != nil {
					t.Fatal(err)
				}
				switch mode {
				case "missing_version":
					delete(fields, "Version")
				case "missing_access":
					delete(fields, "AccessHash")
				case "missing_markets":
					delete(fields, "MarketsHash")
				case "missing_started":
					delete(fields, "Started")
				case "wrong_access":
					fields["AccessHash"] = json.RawMessage(`[0]`)
				}
				var err error
				raw, err = json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
			}
			var mu sync.Mutex
			calls := map[string]int{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				path := req.URL.RequestURI()
				mu.Lock()
				calls[path]++
				mu.Unlock()
				body, ok := fixtures[path]
				if !ok {
					t.Errorf("unexpected provider path %s", path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			next, err := NewService(db, s.cfg)
			if err != nil {
				t.Fatal(err)
			}
			next.apiURL, next.client = server.URL, server.Client()
			next.importSourceRequests.interval = time.Nanosecond
			got, checkpoint, err := next.readSelectedImportSegment(ctx, owner, store, scope, item, raw)
			mu.Lock()
			defer mu.Unlock()
			if mode != "legacy" && mode != "up" {
				want := ErrImportCheckpointExpired
				if mode == "wrong_order" {
					want = ErrImportSelectionChanged
				}
				if !errors.Is(err, want) || len(checkpoint) != 0 || !reflect.DeepEqual(got, ImportSource{}) ||
					(mode != "wrong_order" && len(calls) != 0) {
					t.Fatalf("invalid checkpoint resumed: source=%+v err=%v calls=%v", got, err, calls)
				}
				return
			}
			if err != nil || len(checkpoint) != 0 || got.Key != (ImportSourceKey{owner, row.sellerID, model, key}) {
				t.Fatalf("v1 checkpoint did not resume: source=%+v err=%v", got, err)
			}
			if mode == "up" {
				if len(got.Variants) != 2 || calls["/marketplace/user-products/U1/mapping"] != 0 || calls["/user-products/MLBU1"] != 0 ||
					calls["/marketplace/user-products/U2/mapping"] != 1 || calls["/sites/CBT/user-products-families/500"] != 2 {
					t.Fatalf("v1 UP replay did not preserve read order: calls=%v variants=%d", calls, len(got.Variants))
				}
			} else if got.Legacy == nil || len(got.Aliases) != 1 || calls["/items/CBT90/marketplace_items"] != 0 ||
				calls["/marketplace/items/CBT90/migration_live_listing"] != 2 {
				t.Fatalf("v1 Legacy replay did not preserve read order: calls=%v", calls)
			}
		})
	}
}

func TestWB06D32AuthorizedIdentityEntry(t *testing.T) {
	for _, mode := range []string{"legacy", "up", "foreign_owner", "unauthorized_site", "unverified_markets", "expiring", "authorization_changed", "read_failure", "uptin_wait", "mapping_conflict", "token_rotation"} {
		t.Run(mode, func(t *testing.T) {
			s, db, owner, store := setupRefreshTest(t)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store); err != nil {
				t.Fatal(err)
			}
			scope := ListingScope{Site: "MLB", Logistic: "remote"}
			row, _, err := s.listingScope(ctx, owner, store, scope)
			if err != nil {
				t.Fatal(err)
			}
			fixtures := wb06D32Fixture(row.sellerID)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				n := calls.Add(1)
				path := req.URL.RequestURI()
				if req.Method != http.MethodGet || req.Header.Get("Authorization") != "Bearer synthetic_old_access" {
					t.Error("unexpected provider request")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if strings.Contains(path, "/description") {
					t.Error("light identity fetched description")
				}
				if n == 1 && mode == "authorization_changed" {
					if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=marketplaces || '[{"user_id":987655,"site_id":"MLM","logistic_type":"remote"}]'::jsonb WHERE id=$1::uuid`, store); err != nil {
						t.Error(err)
					}
				}
				if mode == "read_failure" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if mode == "uptin_wait" && path == "/marketplace/items/CBT90/migration_live_listing" {
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"message":"The item variations are not migrated yet"}`)
					return
				}
				if mode == "mapping_conflict" && path == "/marketplace/user-products/U1/mapping" {
					fmt.Fprint(w, `[{"item_id":"CBT1","owner_id":1,"site_id":"CBT","siteless_user_product_id":"U1","site_items":[]}]`)
					return
				}
				body, ok := fixtures[path]
				if !ok {
					t.Errorf("unexpected provider path %s", path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			s.apiURL, s.client = server.URL, server.Client()
			s.importSourceRequests.interval = time.Nanosecond
			selection := copyBatchSelection{StoreID: store, Site: "MLB", Logistic: "remote", ItemID: "MLB90"}
			want, wantCalls := copyBatchResolved, int32(4)
			switch mode {
			case "up", "mapping_conflict":
				selection.ItemID, wantCalls = "MLB1", 6
				if mode == "mapping_conflict" {
					want, wantCalls = copyBatchMerchantUnresolved, 5
				}
			case "foreign_owner":
				owner, want, wantCalls = "11111111-1111-4111-8111-111111111111", copyBatchRejected, 0
			case "unauthorized_site":
				selection.Site, selection.ItemID, want, wantCalls = "MLM", "MLM90", copyBatchRejected, 0
			case "unverified_markets":
				if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces_status='unverified' WHERE id=$1::uuid`, store); err != nil {
					t.Fatal(err)
				}
				want, wantCalls = copyBatchUnpartitioned, 0
			case "expiring":
				if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 seconds' WHERE id=$1::uuid`, store); err != nil {
					t.Fatal(err)
				}
				want, wantCalls = copyBatchMerchantUnresolved, 0
			case "authorization_changed":
				want = copyBatchUnpartitioned
			case "read_failure":
				want, wantCalls = copyBatchMerchantUnresolved, 1
			case "uptin_wait":
				want, wantCalls = copyBatchMerchantUnresolved, 3
			}
			got, err := s.readCopyBatchIdentity(ctx, owner, selection)
			if err != nil || got.State != want || got.Selection != selection || calls.Load() != wantCalls {
				t.Fatalf("state=%s want=%s calls=%d want=%d cause=%v err=%v", got.State, want, calls.Load(), wantCalls, got.Cause, err)
			}
			if want == copyBatchResolved || want == copyBatchMerchantUnresolved {
				if got.Merchant != row.sellerID || got.ObservedAt.IsZero() || got.AccessHash == ([32]byte{}) || got.MarketsHash == ([32]byte{}) {
					t.Fatal("verified partition evidence lost")
				}
			} else if got.Merchant != "" {
				t.Fatal("unknown or rejected partition disclosed")
			}
			if want == copyBatchResolved {
				if got.Cause != nil || got.Identity == nil || !validCopyBatchIdentity(owner, row.sellerID, *got.Identity) {
					t.Fatalf("invalid resolved evidence: %+v", got)
				}
			} else if got.Identity != nil || got.Cause == nil {
				t.Fatalf("failed business outcome ambiguous: %+v", got)
			}
			if mode == "uptin_wait" {
				if _, waiting := importMigrationWaitDelay(got.Cause, time.Now()); !waiting {
					t.Fatal("migration wait lost")
				}
			}
			if mode == "token_rotation" {
				access, err := s.cipher.Seal("synthetic_old_access", tokenAAD(owner, row.sellerID, "access"))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_ciphertext=$2,access_token_expires_at=now()+interval '30 minutes' WHERE id=$1::uuid`, store, access); err != nil {
					t.Fatal(err)
				}
				next, err := s.readCopyBatchIdentity(ctx, owner, selection)
				if err != nil || next.State != copyBatchResolved || next.AccessHash == got.AccessHash || next.MarketsHash != got.MarketsHash {
					t.Fatalf("stable identity after token refresh: %+v %v", next, err)
				}
			}
		})
	}
}
