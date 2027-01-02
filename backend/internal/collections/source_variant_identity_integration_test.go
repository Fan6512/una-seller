package collections_test

import (
	"errors"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
	"reflect"
	"testing"
)

func TestSourceVariantIdentityPG17(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000009860"
	const other = "2a9c0000-0000-4000-8000-000000009861"
	store, ctx := disposableDB(t, owner)
	t.Cleanup(func() { _, _ = store.DB.Exec(ctx, "DELETE FROM app.own_products WHERE owner_user_id=$1", owner) })
	base := `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/B111119860","title":"Synthetic pouch","price":"100.00","currency":"USD","collection_status":"complete","variants":`
	save := func(variants string) (collections.Product, error) {
		p, _, err := store.Save(ctx, owner, inputJSON(t, base+variants+`}`))
		return p, err
	}
	original := `[{"attributes":{"Color":"1PC"},"source_child_id":"B111119861","source_child_id_provenance":"amazon_option_asin","price":"11.99","currency":"USD","image_urls":["https://example.com/one.png"]},{"attributes":{"Color":"2PCS"},"source_child_id":"B111119862","source_child_id_provenance":"amazon_option_url","price":"20.99","currency":"USD","image_urls":["https://example.com/two.png"]},{"attributes":{"Color":"3PCS"},"source_child_id":"B111119863","source_child_id_provenance":"amazon_option_asin"}]`
	p, err := save(original)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Variants) != 3 || p.Variants[2].Price != nil || p.Variants[2].Currency != nil || p.Variants[0].Price == nil || *p.Variants[0].Price != "11.9900" || p.Variants[1].Price == nil || *p.Variants[1].Price != "20.9900" || p.Variants[0].SourceChildID == nil || *p.Variants[0].SourceChildID != "B111119861" || p.Variants[1].SourceChildIDProvenance == nil || *p.Variants[1].SourceChildIDProvenance != "amazon_option_url" || !reflect.DeepEqual(p.Variants[1].ImageURLs, []string{"https://example.com/two.png"}) {
		t.Fatalf("bad source variant evidence %+v", p.Variants)
	}
	own, _, err := store.Promote(ctx, owner, p.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(own.Variants, p.Variants) {
		t.Fatal("promotion lost evidence")
	}
	prior := p.Variants
	for _, bad := range []string{
		`[{"attributes":{"Color":"1PC"},"source_child_id":"B111119862","source_child_id_provenance":"amazon_option_asin"}]`,
		`[{"attributes":{"Color":"new"},"source_child_id":"B111119861","source_child_id_provenance":"amazon_option_asin"}]`,
		`[{"attributes":{"Color":"a"},"source_child_id":"B111119861","source_child_id_provenance":"amazon_option_asin"},{"attributes":{"Color":"b"},"source_child_id":"B111119861","source_child_id_provenance":"amazon_option_url"}]`,
		`[{"attributes":{"Color":"new"},"source_child_id":"b111119864","source_child_id_provenance":"amazon_option_url"}]`,
		`[{"attributes":{"Color":"new"},"source_child_id":"B111119864"}]`,
		`[{"attributes":{"Color":"new"},"source_child_id":"B111119864","source_child_id_provenance":"amazon_option_url","price":"4.00"}]`,
	} {
		if _, err = save(bad); err == nil {
			t.Fatal("accepted contradictory or malformed evidence")
		}
		after, e := store.Get(ctx, owner, p.ID)
		if e != nil || !reflect.DeepEqual(after.Variants, prior) {
			t.Fatal("conflict changed prior source")
		}
	}
	if _, err = save(`[{"attributes":{"Color":"1PC"},"price":"100.00","currency":"USD","image_urls":["https://example.com/wrong.png"]}]`); err != nil {
		t.Fatal(err)
	}
	after, err := store.Get(ctx, owner, p.ID)
	if err != nil || !reflect.DeepEqual(after.Variants, prior) {
		t.Fatal("unverified capture changed verified variants")
	}
	if _, err = save(`[{"attributes":{"Color":"1PC"},"source_child_id":"B111119861","source_child_id_provenance":"amazon_option_asin","price":"12.99","currency":"USD"}]`); err != nil {
		t.Fatal(err)
	}
	again, err := store.GetOwnProduct(ctx, owner, own.ID)
	if err != nil || !reflect.DeepEqual(again.Variants, prior) {
		t.Fatal("recapture changed approved snapshot")
	}
	if _, err = store.Get(ctx, other, p.ID); !errors.Is(err, collections.ErrNotFound) {
		t.Fatal("source leaked between owners")
	}
	if _, err = store.GetOwnProduct(ctx, other, own.ID); !errors.Is(err, collections.ErrNotFound) {
		t.Fatal("approved snapshot leaked")
	}
	legacyBase := `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/B111119870","title":"Legacy fixture","collection_status":"partial","variants":`
	saveLegacy := func(variants string) (collections.Product, error) {
		p, _, e := store.Save(ctx, owner, inputJSON(t, legacyBase+variants+`}`))
		return p, e
	}
	legacy, e := saveLegacy(`[{"attributes":{"Size":"Large"},"price":"8.00","currency":"USD","image_urls":["https://example.com/old.png"]}]`)
	if e != nil {
		t.Fatal(e)
	}
	legacyOwn, _, e := store.Promote(ctx, owner, legacy.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	for _, pending := range []string{
		`[{"attributes":{"Size":"Large"},"source_child_id":"B111119871","source_child_id_provenance":"amazon_option_asin"}]`,
		`[{"attributes":{"Size":"Large"},"source_child_id":"B111119871","source_child_id_provenance":"amazon_option_asin","price":"9.00","currency":"USD"}]`,
		`[{"attributes":{"Size":"Large"},"source_child_id":"B111119871","source_child_id_provenance":"amazon_option_asin","image_urls":["https://example.com/new.png"]}]`,
	} {
		if _, e = saveLegacy(pending); e == nil {
			t.Fatal("adoption discarded old evidence")
		}
		retained, e := store.Get(ctx, owner, legacy.ID)
		if e != nil || !reflect.DeepEqual(retained.Variants, legacy.Variants) {
			t.Fatal("failed adoption changed source")
		}
	}
	adopted, e := saveLegacy(`[{"attributes":{"Size":"Large"},"source_child_id":"B111119871","source_child_id_provenance":"amazon_option_asin","price":"9.00","currency":"USD","image_urls":["https://example.com/new.png"]}]`)
	if e != nil || len(adopted.Variants) != 1 || adopted.Variants[0].SourceChildID == nil || *adopted.Variants[0].SourceChildID != "B111119871" ||
		adopted.Variants[0].Price == nil || *adopted.Variants[0].Price != "9.0000" || !reflect.DeepEqual(adopted.Variants[0].ImageURLs, []string{"https://example.com/new.png"}) {
		t.Fatal("full explicit adoption failed", e)
	}
	legacySnapshot, e := store.GetOwnProduct(ctx, owner, legacyOwn.ID)
	if e != nil || !reflect.DeepEqual(legacySnapshot.Variants, legacy.Variants) {
		t.Fatal("adoption changed approved snapshot")
	}

	if err = migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal(err)
	}
}
