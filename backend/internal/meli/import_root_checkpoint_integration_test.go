package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWB06RootCheckpointHundredSKU(t *testing.T) {
	for _, mode := range []string{"complete", "changed_membership", "expired_evidence"} {
		t.Run(mode, func(t *testing.T) {
			s, db, owner, store := setupRefreshTest(t)
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
			create := func(ctx context.Context, tx pgx.Tx, id string) error {
				_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLB','https://example.invalid/'||$2::uuid::text,'source','edited')`, owner, id)
				return err
			}
			original, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, "CBT900", "MLB900"), nil, create)
			if err != nil {
				t.Fatal(err)
			}
			var oldVariations, migrationItems []string
			var members []string
			for i := 1; i <= 100; i++ {
				oldVariations = append(oldVariations, fmt.Sprintf(`{"id":%d}`, 1000+i))
				migrationItems = append(migrationItems, fmt.Sprintf(`{"variation_id":%d,"new_item_id":"CBT%d","new_user_product_id":"U%d","migration_status":"completed","migration_completed":"2026-04-20T20:16:14Z"}`, 1000+i, i, i))
				members = append(members, "U"+strconv.Itoa(i))
			}
			var calls atomic.Int32
			var changed atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
					t.Error("unexpected checkpoint request")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				path := r.URL.Path
				switch path {
				case "/marketplace/items/CBT900":
					fmt.Fprintf(w, `{"id":"CBT900","site_id":"CBT","seller_id":%s,"status":"closed","variations":[%s]}`, merchant, strings.Join(oldVariations, ","))
					return
				case "/marketplace/items/CBT900/migration_live_listing":
					fmt.Fprintf(w, `{"item_id":"CBT900","site_id":"CBT","migration_completed":"2026-04-20T20:16:14Z","activation_completed":"2026-04-20T20:16:14Z","new_items":[%s]}`, strings.Join(migrationItems, ","))
					return
				case "/sites/CBT/user-products-families/500":
					current := members
					if changed.Load() {
						current = members[:99]
					}
					raw, _ := json.Marshal(current)
					fmt.Fprintf(w, `{"family_id":500,"user_id":%s,"user_products_ids":%s}`, merchant, raw)
					return
				}
				for i := 1; i <= 100; i++ {
					n := strconv.Itoa(i)
					switch path {
					case "/marketplace/items/CBT" + n:
						fmt.Fprintf(w, `{"id":"CBT%s","site_id":"CBT","seller_id":%s,"status":"active","siteless_user_product_id":"U%s","marketplace_items":[{"item_id":"MLB%s","site_id":"MLB","logistic_type":"remote"}]}`, n, merchant, n, n)
						return
					case "/marketplace/items/MLB" + n:
						fmt.Fprintf(w, `{"id":"MLB%s","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT%s","user_product_id":"MLBU%s","siteless_user_product_id":"U%s"}`, n, n, n, n)
						return
					case "/user-products/U" + n:
						fmt.Fprintf(w, `{"id":"U%s","user_id":%s,"family_id":500}`, n, merchant)
						return
					case "/user-products/MLBU" + n:
						fmt.Fprintf(w, `{"id":"MLBU%s","user_id":987654,"family_id":600}`, n)
						return
					case "/marketplace/user-products/U" + n + "/mapping":
						fmt.Fprintf(w, `[{"item_id":"CBT%s","owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U%s","site_items":[{"item_id":"MLB%s","site_id":"MLB","logistic_type":"remote"}]}]`, n, merchant, n, n)
						return
					case "/marketplace/items/CBT" + n + "/description":
						fmt.Fprint(w, `{"plain_text":"source"}`)
						return
					}
				}
				t.Errorf("unexpected checkpoint path %s", path)
				w.WriteHeader(http.StatusNotFound)
			}))
			defer server.Close()
			scope := ListingScope{Site: "MLB", Logistic: "remote"}
			var lastErr error
			for pass := 0; pass < 8; pass++ {
				next, err := NewService(db, s.cfg)
				if err != nil {
					t.Fatal(err)
				}
				next.apiURL, next.client = server.URL, server.Client()
				next.importSourceRequests.interval = time.Nanosecond
				if err := next.seedImportRootChecks(ctx, owner, store); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET next_check_at=clock_timestamp()-interval '1 second'
 WHERE owner_user_id=$1::uuid AND root_item_id='CBT900'`, owner); err != nil {
					t.Fatal(err)
				}
				before := calls.Load()
				worked, err := next.reconcileClaimedImportRoot(ctx, owner, store, scope)
				if !worked || calls.Load()-before > maxImportSourceCalls {
					t.Fatalf("pass %d worked=%t GET=%d err=%v", pass, worked, calls.Load()-before, err)
				}
				lastErr = err
				if !errors.Is(err, ErrImportSourceBudgetExceeded) {
					break
				}
				var count int
				if err := db.QueryRow(ctx, `SELECT jsonb_array_length(read_checkpoint->'Reads') FROM app.meli_import_root_checks
 WHERE owner_user_id=$1::uuid AND root_item_id='CBT900'`, owner).Scan(&count); err != nil || count <= 0 {
					t.Fatalf("checkpoint missing: %d %v", count, err)
				}
				if mode == "changed_membership" {
					changed.Store(true)
				}
				if mode == "expired_evidence" {
					if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks
 SET read_checkpoint=jsonb_set(read_checkpoint,'{Started}',to_jsonb(clock_timestamp()-interval '3 minutes'))
 WHERE owner_user_id=$1::uuid AND root_item_id='CBT900'`, owner); err != nil {
						t.Fatal(err)
					}
				}
			}
			var state string
			var membersCount, families int
			var cleared bool
			if err := db.QueryRow(ctx, `SELECT state,read_checkpoint IS NULL,
 (SELECT count(*) FROM app.meli_import_identities WHERE own_product_id=$2::uuid AND identity_kind='siteless'),
 (SELECT count(*) FROM app.meli_import_identities WHERE own_product_id=$2::uuid AND identity_kind='family')
 FROM app.meli_import_root_checks WHERE owner_user_id=$1::uuid AND root_item_id='CBT900'`, owner, original.productID).Scan(&state, &cleared, &membersCount, &families); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "complete":
				if lastErr != nil || state != "migrated" || !cleared || membersCount != 100 || families != 1 || calls.Load() <= maxImportSourceCalls {
					t.Fatalf("large Family incomplete: state=%s cleared=%t SKU=%d family=%d GET=%d err=%v", state, cleared, membersCount, families, calls.Load(), lastErr)
				}
			case "changed_membership":
				if !errors.Is(lastErr, errImportCheckpointChanged) || !cleared || membersCount != 0 || families != 0 {
					t.Fatalf("changed manifest accepted: %s %d %d %v", state, membersCount, families, lastErr)
				}
			case "expired_evidence":
				if !errors.Is(lastErr, ErrImportFreshEvidenceRequired) || !cleared || membersCount != 0 || families != 0 {
					t.Fatalf("expired checkpoint promoted: %s %d %d %v", state, membersCount, families, lastErr)
				}
			}
		})
	}
}
