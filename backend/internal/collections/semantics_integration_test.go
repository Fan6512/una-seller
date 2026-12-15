package collections_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func disposableDB(t *testing.T, owner string) (*collections.Store, context.Context) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	store, err := collections.Open(ctx, dsn)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, store.DB); err != nil {
		store.DB.Close()
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_, _ = store.DB.Exec(cleanupCtx, `DELETE FROM app.source_products WHERE owner_user_id=$1`, owner)
		_, _ = store.DB.Exec(cleanupCtx, `DELETE FROM app.users WHERE id=$1`, owner)
		store.DB.Close()
		cancel()
	})
	return store, ctx
}

func inputJSON(t *testing.T, raw string) collections.Input {
	t.Helper()
	var in collections.Input
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		t.Fatal(err)
	}
	return in
}

func TestCompleteNullPreservesObservedArrays(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000000014"
	store, ctx := disposableDB(t, owner)
	first := inputJSON(t, `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/B111111114","title":"Synthetic complete null test","description":"Old description","bullet_points":["Old bullet"],"images":[{"url":"https://example.com/old.jpg","type":"main"}],"variants":[{"attributes":{"Color":"Red"},"price":"1.00","image_urls":["https://example.com/variant.jpg"]}],"collection_status":"complete"}`)
	p, created, err := store.Save(ctx, owner, first)
	if err != nil || !created || len(p.Images) != 1 || len(p.Variants) != 1 {
		t.Fatalf("seed: created=%v err=%v product=%+v", created, err, p)
	}
	clear := inputJSON(t, `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/B111111114","collection_status":"complete","description":null,"bullet_points":null,"images":null,"variants":null}`)
	got, created, err := store.Save(ctx, owner, clear)
	if err != nil || created {
		t.Fatalf("clear: created=%v err=%v", created, err)
	}
	if got.ID != p.ID || got.Description == nil || *got.Description != "Old description" || len(got.BulletPoints) != 1 || len(got.Images) != 1 || len(got.Variants) != 1 {
		t.Fatalf("explicit null erased observed data in complete capture: %+v", got)
	}
	// Partial null must also retain observed data.
	again := inputJSON(t, `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/B111111114","collection_status":"partial","images":null,"variants":null,"bullet_points":null}`)
	got, _, err = store.Save(ctx, owner, again)
	if err != nil || len(got.Images) != 1 || len(got.Variants) != 1 || len(got.BulletPoints) != 1 {
		t.Fatalf("partial null unexpectedly changed data: err=%v product=%+v", err, got)
	}
}

func TestPartialVariantAppendKeepsOrder(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000000015"
	store, ctx := disposableDB(t, owner)
	seed := inputJSON(t, `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/B111111115","title":"Synthetic variant order test","collection_status":"complete","variants":[{"attributes":{"Color":"A"}},{"attributes":{"Color":"B"}}]}`)
	p, created, err := store.Save(ctx, owner, seed)
	if err != nil || !created || len(p.Variants) != 2 {
		t.Fatalf("seed: created=%v err=%v product=%+v", created, err, p)
	}
	partial := inputJSON(t, `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/B111111115","collection_status":"partial","variants":[{"attributes":{"Color":"C"}}]}`)
	p, created, err = store.Save(ctx, owner, partial)
	if err != nil || created || len(p.Variants) != 3 {
		t.Fatalf("append: created=%v err=%v product=%+v", created, err, p)
	}
	for i, want := range []string{"A", "B", "C"} {
		if p.Variants[i].Attributes["Color"] != want {
			t.Fatalf("variant index %d: got %+v, want %s", i, p.Variants[i].Attributes, want)
		}
	}
	rows, err := store.DB.Query(ctx, `SELECT sort_order FROM app.source_product_variants WHERE source_product_id=$1 ORDER BY sort_order,id`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	order := 0
	for rows.Next() {
		var found int
		if err := rows.Scan(&found); err != nil {
			t.Fatal(err)
		}
		if found != order {
			t.Fatalf("variant sort_order collision at index %d: %d", order, found)
		}
		order++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if order != 3 {
		t.Fatalf("expected 3 variant rows, got %d", order)
	}
}

func TestMeliRecaptureAliasesConcurrent(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000000016"
	store, ctx := disposableDB(t, owner)
	inputs := []collections.Input{
		inputJSON(t, `{"source_platform":"mercadolibre","source_site":"MLM","source_url":"https://articulo.mercadolibre.com.mx/MLM-12345-first-_JM","title":"First","collection_status":"partial"}`),
		inputJSON(t, `{"source_platform":"mercadolibre","source_site":"MLM","source_url":"https://www.mercadolibre.com.mx/%4dLM%2d12345-second-_JM%2F%2F","title":"Second","collection_status":"partial"}`),
		inputJSON(t, `{"source_platform":"mercadolibre","source_site":"MLM","source_url":"https://m.mercadolibre.com.mx/MLM-12345-third//","title":"Third","collection_status":"partial"}`),
		inputJSON(t, `{"source_platform":"mercadolibre","source_site":"MLM","source_url":"https://mercadolibre.com.mx/MLM-12345-fourth/%2f/","title":"Fourth","collection_status":"partial"}`),
	}
	type outcome struct {
		id      string
		created bool
		err     error
	}
	done := make(chan outcome, len(inputs))
	for _, in := range inputs {
		go func(in collections.Input) {
			p, created, err := store.Save(ctx, owner, in)
			done <- outcome{p.ID, created, err}
		}(in)
	}
	var id string
	createdCount := 0
	for range inputs {
		got := <-done
		if got.err != nil || got.id == "" || (id != "" && got.id != id) {
			t.Fatalf("concurrent alias mismatch: expected %q, got %+v", id, got)
		}
		id = got.id
		if got.created {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("expected one creation, got %d", createdCount)
	}
	var count int
	if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM app.source_products WHERE owner_user_id=$1`, owner).Scan(&count); err != nil || count != 1 {
		t.Fatalf("source count %d: %v", count, err)
	}
}

func TestMeliHistoricalAliasesAndPartialBullets(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000000018"
	store, ctx := disposableDB(t, owner)
	seed := inputJSON(t, `{"source_platform":"mercadolibre","source_site":"MLM","source_url":"https://m.mercadolibre.com.mx/MLM-23456-original//","title":"Original","collection_status":"complete","bullet_points":["One","Two","Three"]}`)
	p, created, err := store.Save(ctx, owner, seed)
	if err != nil || !created {
		t.Fatalf("seed: %v %v", created, err)
	}
	// Simulate a row written by the historical normalizer.
	if _, err := store.DB.Exec(ctx, `UPDATE app.source_products SET normalized_url='https://mercadolibre.com.mx/%4DLM%2D23456-original' WHERE id=$1`, p.ID); err != nil {
		t.Fatal(err)
	}
	recapture := inputJSON(t, `{"source_platform":"mercadolibre","source_site":"MLM","source_url":"https://www.mercadolibre.com.mx/MLM-23456-new%2f%2F","title":"Updated","collection_status":"partial","bullet_points":["Two","Four","Four"]}`)
	got, created, err := store.Save(ctx, owner, recapture)
	if err != nil || created || got.ID != p.ID {
		t.Fatalf("legacy reuse: %+v %v %v", got, created, err)
	}
	if len(got.BulletPoints) != 4 || got.BulletPoints[0] != "One" || got.BulletPoints[1] != "Two" || got.BulletPoints[2] != "Three" || got.BulletPoints[3] != "Four" {
		t.Fatalf("partial lost known bullets: %+v", got.BulletPoints)
	}
	if _, err := store.DB.Exec(ctx, `UPDATE app.source_products SET source_url='https://mercadolibre.com.mx/p/MLM23456' WHERE id=$1`, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Save(ctx, owner, recapture); err == nil {
		t.Fatal("unverified historical identity reused")
	}
	if _, err := store.DB.Exec(ctx, `UPDATE app.source_products SET source_url='https://m.mercadolibre.com.mx/MLM-23456-original/%2f/' WHERE id=$1`, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `INSERT INTO app.source_products(owner_user_id,source_platform,source_site,source_url,normalized_url,title,collection_status)
 VALUES($1,'mercadolibre','MLM','https://articulo.mercadolibre.com.mx/MLM-23456-other//','https://mercadolibre.com.mx/MLM-23456-other','Historical collision','complete')`, owner); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Save(ctx, owner, recapture); err == nil {
		t.Fatal("historical collision silently merged")
	}
	var count int
	if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM app.source_products WHERE owner_user_id=$1`, owner).Scan(&count); err != nil || count != 2 {
		t.Fatalf("collision changed row count: %d %v", count, err)
	}
}

func TestMeliAliasScopeIsolation(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000000019"
	const other = "2a9c0000-0000-4000-8000-000000000020"
	store, ctx := disposableDB(t, owner)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = store.DB.Exec(cleanup, `DELETE FROM app.source_products WHERE owner_user_id=$1`, other)
		_, _ = store.DB.Exec(cleanup, `DELETE FROM app.users WHERE id=$1`, other)
	})
	mx := inputJSON(t, `{"source_platform":"mercadolibre","source_site":"MLM","source_url":"https://www.mercadolibre.com.mx/MLM-34567-a","title":"MX","collection_status":"partial"}`)
	br := inputJSON(t, `{"source_platform":"mercadolibre","source_site":"MLB","source_url":"https://produto.mercadolivre.com.br/MLB-34567-a","title":"BR","collection_status":"partial"}`)
	a, created, err := store.Save(ctx, owner, mx)
	if err != nil || !created {
		t.Fatalf("MX seed: %v %v", created, err)
	}
	b, created, err := store.Save(ctx, owner, br)
	if err != nil || !created || a.ID == b.ID {
		t.Fatalf("site isolation: %v %v", created, err)
	}
	c, created, err := store.Save(ctx, other, mx)
	if err != nil || !created || c.ID == a.ID || c.ID == b.ID {
		t.Fatalf("owner isolation: %v %v", created, err)
	}
	mx.SourceURL = "https://m.mercadolibre.com.mx/MLM-34568-b"
	d, created, err := store.Save(ctx, owner, mx)
	if err != nil || !created || d.ID == a.ID || d.ID == b.ID || d.ID == c.ID {
		t.Fatalf("different item isolation: %v %v", created, err)
	}
}

func TestMeliHistoricalBareItemTrailingSeparators(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000000021"
	store, ctx := disposableDB(t, owner)
	seed := inputJSON(t, `{"source_platform":"mercadolibre","source_site":"MLM","source_url":"https://www.mercadolibre.com.mx/MLM-45678%2F%2f","title":"Bare item","collection_status":"partial"}`)
	p, created, err := store.Save(ctx, owner, seed)
	if err != nil || !created {
		t.Fatalf("seed: %v %v", created, err)
	}
	// Exercise the historical lookup even with retained escaped separators.
	if _, err := store.DB.Exec(ctx, `UPDATE app.source_products SET normalized_url='https://mercadolibre.com.mx/%4DLM%2D45678%2F/' WHERE id=$1`, p.ID); err != nil {
		t.Fatal(err)
	}
	seed.SourceURL = "https://articulo.mercadolibre.com.mx/MLM-45678-new///"
	got, created, err := store.Save(ctx, owner, seed)
	if err != nil || created || got.ID != p.ID {
		t.Fatalf("historical bare identity: %+v %v %v", got, created, err)
	}
	var count int
	if err := store.DB.QueryRow(ctx, `SELECT count(*) FROM app.source_products WHERE owner_user_id=$1`, owner).Scan(&count); err != nil || count != 1 {
		t.Fatalf("source count %d: %v", count, err)
	}
}
