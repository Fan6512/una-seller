package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWB06SelectedFamilySegments(t *testing.T) {
	for _, mode := range []string{"complete", "membership_changed", "auth_changed", "rate_limit"} {
		t.Run(mode, func(t *testing.T) {
			s, db, owner, store := setupRefreshTest(t)
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			var merchant string
			if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections
 SET access_token_expires_at=now()+interval '30 minutes',
 marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"},{"user_id":987655,"site_id":"MLM","logistic_type":"remote"}]'::jsonb
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
				t.Fatal(err)
			}
			var calls, descriptions atomic.Int32
			var changed, limited atomic.Bool
			members := make([]string, 100)
			for i := range members {
				members[i] = fmt.Sprintf("U%d", i+1)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
					t.Error("unexpected selected-source request")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if mode == "rate_limit" && n == 60 && limited.CompareAndSwap(false, true) {
					w.Header().Set("Retry-After", "600")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				path := r.URL.Path
				if path == "/sites/CBT/user-products-families/500" {
					m := members
					if changed.Load() {
						m = members[:99]
					}
					raw, _ := json.Marshal(m)
					fmt.Fprintf(w, `{"family_id":500,"user_id":%s,"user_products_ids":%s}`, merchant, raw)
					return
				}
				for i := 1; i <= 100; i++ {
					n := fmt.Sprint(i)
					switch path {
					case "/marketplace/items/CBT" + n:
						fmt.Fprintf(w, `{"id":"CBT%s","site_id":"CBT","seller_id":%s,"siteless_user_product_id":"U%s","category_id":"CBT123","marketplace_items":[{"item_id":"MLB%s","site_id":"MLB","logistic_type":"remote"},{"item_id":"MLM%s","site_id":"MLM","logistic_type":"remote"}]}`, n, merchant, n, n, n)
						return
					case "/user-products/U" + n:
						fmt.Fprintf(w, `{"id":"U%s","user_id":%s,"family_id":500,"family_name":"Product","locale":"en_US","category_id":"CBT123","attributes":[{"id":"COLOR","value_name":"Color %s"}]}`, n, merchant, n)
						return
					case "/marketplace/user-products/U" + n + "/mapping":
						fmt.Fprintf(w, `[{"item_id":"CBT%s","owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U%s","site_items":[{"item_id":"MLB%s","site_id":"MLB","logistic_type":"remote"},{"item_id":"MLM%s","site_id":"MLM","logistic_type":"remote"}]}]`, n, merchant, n, n, n)
						return
					case "/marketplace/items/CBT" + n + "/description":
						descriptions.Add(1)
						fmt.Fprint(w, `{"plain_text":"Product description"}`)
						return
					}
					for _, site := range []string{"MLB", "MLM"} {
						child, host := "987654", "produto.mercadolivre.com.br"
						if site == "MLM" {
							child, host = "987655", "articulo.mercadolibre.com.mx"
						}
						switch path {
						case "/marketplace/items/" + site + n:
							fmt.Fprintf(w, `{"id":"%s%s","site_id":"%s","seller_id":%s,"user_logistic_type":"remote","cbt_item_id":"CBT%s","user_product_id":"%sU%s","siteless_user_product_id":"U%s","title":"Product","permalink":"https://%s/%s%s"}`, site, n, site, child, n, site, n, n, host, site, n)
							return
						case "/user-products/" + site + "U" + n:
							fmt.Fprintf(w, `{"id":"%sU%s","user_id":%s,"family_id":601}`, site, n, child)
							return
						}
					}
				}
				t.Errorf("unexpected source path %s", path)
				w.WriteHeader(http.StatusNotFound)
			}))
			defer server.Close()
			scope := ListingScope{Site: "MLB", Logistic: "remote"}
			var checkpoint []byte
			var source ImportSource
			var err error
			for pass := 0; pass < 10; pass++ {
				// Simulate loss of all process memory between segments.
				next, e := NewService(db, s.cfg)
				if e != nil {
					t.Fatal(e)
				}
				next.apiURL, next.client = server.URL, server.Client()
				next.importSourceRequests.interval = time.Nanosecond
				before := calls.Load()
				source, checkpoint, err = next.readSelectedImportSegment(ctx, owner, store, scope, "MLB1", checkpoint)
				if calls.Load()-before > maxImportSourceCalls {
					t.Fatalf("pass %d exceeded GET budget: %d", pass, calls.Load()-before)
				}
				if err == nil {
					break
				}
				if !reflect.DeepEqual(source, ImportSource{}) {
					t.Fatal("partial source escaped")
				}
				if mode == "rate_limit" && pass == 0 {
					var remote ListingPlatformError
					if !errors.As(err, &remote) || int(remote) != 429 || len(checkpoint) == 0 {
						t.Fatalf("429 checkpoint: %v", err)
					}
					continue
				}
				if mode == "rate_limit" {
					var remote ListingPlatformError
					if !errors.As(err, &remote) || int(remote) != 429 || calls.Load() != before || len(checkpoint) == 0 {
						t.Fatalf("persisted cooldown bypassed: %v", err)
					}
					return
				}
				if pass == 0 {
					if !errors.Is(err, ErrImportSourceBudgetExceeded) || len(checkpoint) == 0 {
						t.Fatalf("first segment: %v", err)
					}
					switch mode {
					case "membership_changed":
						changed.Store(true)
					case "auth_changed":
						if _, e := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=marketplaces || '[{"user_id":987656,"site_id":"MLC","logistic_type":"remote"}]'::jsonb WHERE id=$1::uuid`, store); e != nil {
							t.Fatal(e)
						}
					}
					continue
				}
				if mode == "membership_changed" {
					if !errors.Is(err, ErrImportSelectionChanged) || len(checkpoint) != 0 {
						t.Fatalf("changed members accepted: %v", err)
					}
					return
				}
				if mode == "auth_changed" {
					if !errors.Is(err, ErrImportCheckpointExpired) || len(checkpoint) != 0 || calls.Load() != before {
						t.Fatalf("changed auth replayed: %v", err)
					}
					return
				}
				if !errors.Is(err, ErrImportSourceBudgetExceeded) || len(checkpoint) == 0 {
					t.Fatalf("segment %d: %v", pass, err)
				}
			}
			if mode != "complete" || err != nil || len(checkpoint) != 0 || len(source.Variants) != 100 || descriptions.Load() != 200 || calls.Load() <= maxImportSourceCalls {
				t.Fatalf("complete source: mode=%s members=%d descriptions=%d GET=%d err=%v", mode, len(source.Variants), descriptions.Load(), calls.Load(), err)
			}
			for _, v := range source.Variants {
				if len(v.Aliases) != 2 {
					t.Fatal("site coverage lost")
				}
			}
			candidate, err := projectImportProduct(source)
			if err != nil || candidate.Product.ListingFields.Variants == nil || len(*candidate.Product.ListingFields.Variants) != 100 ||
				candidate.Product.ID != "" || len(candidate.VariantIDs) != 100 {
				t.Fatalf("candidate not complete: %v", err)
			}
		})
	}
}

func TestWB06SelectedCheckpointBinding(t *testing.T) {
	p := importSelectedCheckpoint{Reads: []importSegmentRead{{Path: "/a", Body: json.RawMessage(`{"id":"a"}`)}}}
	cursor := 0
	fresh := func(string, any) error { t.Fatal("unexpected fresh request"); return nil }
	var raw json.RawMessage
	if err := p.getter(fresh, &cursor)("/b", &raw); !errors.Is(err, ErrImportSelectionChanged) {
		t.Fatalf("different replay sequence accepted: %v", err)
	}
	p.Reads[0].Body = json.RawMessage(`{"data":"` + strings.Repeat("x", importSegmentBytes) + `"}`)
	if _, err := p.encode(); !errors.Is(err, ErrImportCheckpointLimit) {
		t.Fatalf("oversized checkpoint: %v", err)
	}
	if !sameImportSegmentVariations(json.RawMessage(`[{"id":9007199254740993},{"id":9007199254740994}]`), json.RawMessage(`[{"id":9007199254740994},{"id":9007199254740993}]`)) ||
		sameImportSegmentVariations(json.RawMessage(`[]`), json.RawMessage(`null`)) ||
		sameImportSegmentVariations(json.RawMessage(`[{"id":9007199254740993}]`), json.RawMessage(`[{"id":9007199254740994}]`)) {
		t.Fatal("legacy variation membership comparison is not exact")
	}
}
