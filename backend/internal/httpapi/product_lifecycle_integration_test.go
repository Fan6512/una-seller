package httpapi

import (
	"context"
	"errors"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/media"
	"github.com/Fan6512/una-seller/backend/migrations"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProductNumberAndLifecyclePG17(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("disposable PG17 required")
		}
		t.Skip("requires disposable PG17")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	s, e := collections.Open(ctx, dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer s.DB.Close()
	if e = migrations.Apply(ctx, s.DB); e != nil {
		t.Fatal(e)
	}
	owner := ""
	other := ""
	for _, v := range []*string{&owner, &other} {
		if e = s.DB.QueryRow(ctx, `INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text`).Scan(v); e != nil {
			t.Fatal(e)
		}
	}
	defer func() {
		for _, table := range []string{"cbt_publication_attempts", "meli_copy_tasks", "own_products", "meli_store_connections"} {
			if _, e := s.DB.Exec(ctx, "DELETE FROM app."+table+" WHERE owner_user_id IN ($1,$2)", owner, other); e != nil {
				t.Error(e)
			}
		}
		if _, e := s.DB.Exec(ctx, "DELETE FROM app.users WHERE id IN ($1,$2)", owner, other); e != nil {
			t.Error(e)
		}
	}()
	const N = 12
	type item struct {
		id, code string
		err      error
	}
	var wg sync.WaitGroup
	rows := [N]item{}
	for i := range rows {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rows[i].err = s.DB.QueryRow(ctx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title,notes) VALUES($1,'shop','MLB','https://example.invalid','source','example','human edit') RETURNING id::text,product_number::text`, owner).Scan(&rows[i].id, &rows[i].code)
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, r := range rows {
		n, e := strconv.ParseInt(r.code, 10, 64)
		if r.err != nil || e != nil || n < 100001 || seen[r.code] {
			t.Fatalf("invalid concurrent allocation: %+v", r)
		}
		seen[r.code] = true
	}
	r := rows[0]
	if _, e = s.DB.Exec(ctx, "UPDATE app.own_products SET product_number=product_number+1000000 WHERE id=$1", r.id); e == nil {
		t.Fatal("renumber allowed")
	}
	query := func(who, q string, arch bool, n int) {
		t.Helper()
		items, total, e := s.ListOwnProductPage(ctx, who, q, collections.OwnProductListFilter{Archived: arch}, 24, 0, true)
		if e != nil || len(items) != n || total == nil || *total != int64(n) {
			t.Fatalf("list %q: %d total=%v, %v", q, len(items), total, e)
		}
	}
	query(owner, r.code, false, 1)
	query(owner, strings.ToUpper(r.id), false, 1)
	query(other, r.code, false, 0)
	sel := []collections.ProductSelection{{ID: r.id, Revision: 1}}
	if e = s.SetProductArchive(ctx, other, sel, true); !errors.Is(e, collections.ErrNotFound) {
		t.Fatalf("other tenant %v", e)
	}
	// Test rollback of the entire selection. UUID sort order does not change the result.
	if e = s.SetProductArchive(ctx, owner, []collections.ProductSelection{{ID: r.id, Revision: 1}, {ID: rows[1].id, Revision: 999}}, true); !errors.Is(e, collections.ErrDraftConflict) {
		t.Fatalf("batch mismatch %v", e)
	}
	query(owner, r.code, false, 1)
	var store string
	if e = s.DB.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status) VALUES($1,$2,'disconnected') RETURNING id::text`, owner, owner).Scan(&store); e != nil {
		t.Fatal(e)
	}
	var attempt string
	if e = s.DB.QueryRow(ctx, `INSERT INTO app.cbt_publication_attempts(owner_user_id,own_product_id,store_id,product_revision,site_id,logistic_type,parent_seller_id,site_seller_id,title_mode,site_family_name,payload,payload_sha256) VALUES($1,$2,$3,1,'MLB','remote','123','456','platform_auto','name','x',repeat('0',32)::bytea) RETURNING request_id::text`, owner, r.id, store).Scan(&attempt); e != nil {
		t.Fatal(e)
	}
	for _, state := range []string{"submitting", "pending_verify"} {
		if _, e = s.DB.Exec(ctx, "UPDATE app.cbt_publication_attempts SET state=$2 WHERE request_id=$1", attempt, state); e != nil {
			t.Fatal(e)
		}
		if e = s.SetProductArchive(ctx, owner, sel, true); !errors.Is(e, collections.ErrProductBusy) {
			t.Fatalf("archived %s: %v", state, e)
		}
	}
	if _, e = s.DB.Exec(ctx, "UPDATE app.cbt_publication_attempts SET state='success' WHERE request_id=$1", attempt); e != nil {
		t.Fatal(e)
	}
	if _, e = s.DB.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,position,source_url) VALUES($1,$2,0,'https://example.invalid/photo')`, owner, r.id); e != nil {
		t.Fatal(e)
	}
	if e = s.SetProductArchive(ctx, owner, sel, true); !errors.Is(e, collections.ErrProductBusy) {
		t.Fatalf("pending image accepted: %v", e)
	}
	if _, e = s.DB.Exec(ctx, `UPDATE app.media_refs SET state='failed' WHERE owner_user_id=$1 AND own_product_id=$2`, owner, r.id); e != nil {
		t.Fatal(e)
	}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { results <- s.SetProductArchive(ctx, owner, sel, true) }()
	}
	wins := 0
	for i := 0; i < 2; i++ {
		e := <-results
		if e == nil {
			wins++
		} else if !errors.Is(e, collections.ErrDraftConflict) {
			t.Fatal(e)
		}
	}
	if wins != 1 {
		t.Fatalf("archive winners %d", wins)
	}
	query(owner, r.code, false, 0)
	query(owner, r.code, true, 1)
	p, e := s.GetOwnProduct(ctx, owner, r.id)
	if e != nil || !p.Archived || p.ProductNumber != r.code || p.Notes != "human edit" {
		t.Fatalf("archive readback %+v %v", p, e)
	}
	if _, e = s.UpdateOwnProduct(ctx, owner, r.id, collections.OwnProductEdit{ExpectedRevision: p.Revision, Title: "change"}); !errors.Is(e, collections.ErrDraftConflict) {
		t.Fatalf("archived edit %v", e)
	}
	// An archived copied product must remain readable but must never
	// enter asset intake. A non-configured non-nil asset service is intentional:
	// a missing admission guard would reach lookup/upload and fail this contract.
	if _, e = s.DB.Exec(ctx, `INSERT INTO app.meli_copy_tasks(owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,state,product_id,finished_at)
 VALUES($1,gen_random_uuid(),$2,'123','456','MLB','remote','MLB123','completed',$3,clock_timestamp())`, owner, store, r.id); e != nil {
		t.Fatal(e)
	}
	api := collectionAPI{store: s, verifier: stubVerifier{id: owner}}
	mux := http.NewServeMux()
	gate := &copyRouteStub{enabled: true}
	mux.HandleFunc("/products/{id}/copy-images", api.copyImageRoute(gate, &media.AssetService{}, false))
	mux.HandleFunc("/products/{id}/copy-images/upload", api.copyImageRoute(gate, &media.AssetService{}, true))
	for _, tc := range []struct {
		method, path, kind, body string
		want                     int
	}{
		{"GET", "", "", "", 200},
		{"POST", "/upload", "image/png", "invalid bytes must not enter intake", 409},
		{"POST", "/upload", "application/json", `{"sha256":"test"}`, 409},
	} {
		req := httptest.NewRequest(tc.method, "/products/"+r.id+"/copy-images"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer synthetic-session")
		req.Header.Set("Content-Type", tc.kind)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("archived copy HTTP %s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	// A stale archive selection races the explicit restore. It cannot archive
	// the restored product or increment its revision a second time.
	go func() { results <- s.SetProductArchive(ctx, owner, sel, true) }()
	if e = s.SetProductArchive(ctx, owner, []collections.ProductSelection{{ID: r.id, Revision: p.Revision}}, false); e != nil {
		t.Fatal(e)
	}
	if e = <-results; !errors.Is(e, collections.ErrDraftConflict) {
		t.Fatalf("stale archive racing restore: %v", e)
	}
	restored, e := s.GetOwnProduct(ctx, owner, r.id)
	if e != nil || restored.Archived || restored.ID != r.id || restored.ProductNumber != r.code || restored.Notes != p.Notes || restored.Revision != p.Revision+1 {
		t.Fatalf("restore %+v %v", restored, e)
	}
	var img string
	if e = s.DB.QueryRow(ctx, "SELECT state FROM app.media_refs WHERE owner_user_id=$1 AND own_product_id=$2", owner, r.id).Scan(&img); e != nil || img != "failed" {
		t.Fatal("image reference changed", e)
	}
	var state string
	if e = s.DB.QueryRow(ctx, "SELECT state FROM app.cbt_publication_attempts WHERE request_id=$1 AND own_product_id=$2", attempt, r.id).Scan(&state); e != nil || state != "success" {
		t.Fatalf("history changed %q %v", state, e)
	}
}
