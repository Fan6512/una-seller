package collections_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

func TestCollectedImageWallPostgres(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000009791"
	const other = "2a9c0000-0000-4000-8000-000000009792"
	store, ctx := disposableDB(t, owner)
	t.Cleanup(func() {
		for _, table := range []string{"media_refs", "own_products"} {
			_, _ = store.DB.Exec(ctx, "DELETE FROM app."+table+" WHERE owner_user_id=$1", owner)
		}
	})
	create := func(code string) collections.OwnProduct {
		in := inputJSON(t, `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/`+code+`","title":"Example lamp","images":[{"url":"https://example.com/a.jpg","type":"main"},{"url":"https://example.com/b.jpg","type":"additional"}],"variants":[{"attributes":{"Color":"White"},"price":"24.50","currency":"USD","image_urls":["https://example.com/white.jpg"]}],"collection_status":"complete"}`)
		src, _, err := store.Save(ctx, owner, in)
		if err != nil {
			t.Fatal(err)
		}
		p, _, err := store.Promote(ctx, owner, src.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := create("B111119791")
	if _, err := store.CollectedImageSources(ctx, other, p.ID, p.Revision); !errors.Is(err, collections.ErrNotFound) {
		t.Fatal(err)
	}
	sources, err := store.CollectedImageSources(ctx, owner, p.ID, p.Revision)
	if err != nil || len(sources[""]) != 2 || len(sources["#0"]) != 1 || sources["#0"][0] != "https://example.com/white.jpg" {
		t.Fatalf("sources %v %v", sources, err)
	}
	asset := func(ch string) string {
		var id string
		err := store.DB.QueryRow(ctx, `WITH added AS (INSERT INTO app.media_assets(owner_user_id,sha256,storage_profile,object_key,byte_size,content_type,width,height)
 VALUES ($1::uuid,$2,'test','originals/'||$1::uuid::text||'/'||$2,100,'image/png',10,10)
 ON CONFLICT DO NOTHING RETURNING id::text)
 SELECT id FROM added UNION ALL SELECT id::text FROM app.media_assets
 WHERE owner_user_id=$1::uuid AND sha256=$2 AND storage_profile='test'`, owner, strings.Repeat(ch, 64)).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := asset("a"), asset("b")
	groups := map[string][]string{"": {a, a}}
	if _, err := store.AttachCollectedImages(ctx, owner, p.ID, p.Revision, groups); !errors.Is(err, collections.ErrCopyImageEditInvalid) {
		t.Fatal(err)
	}
	groups["#0"] = []string{other}
	if _, err := store.AttachCollectedImages(ctx, owner, p.ID, p.Revision, groups); !errors.Is(err, collections.ErrCopyImageEditInvalid) {
		t.Fatal(err)
	}
	groups["#0"] = []string{a}
	state, err := store.AttachCollectedImages(ctx, owner, p.ID, p.Revision, groups)
	if err != nil || state.PublicationBlocked != nil || len(state.Slots) != 2 || state.Revision != p.Revision+1 || state.Slots[1].VariantKey == "" {
		t.Fatalf("attach %+v %v", state, err)
	}
	if _, err = store.AttachCollectedImages(ctx, owner, p.ID, p.Revision, nil); !errors.Is(err, collections.ErrDraftConflict) {
		t.Fatal(err)
	}
	if ok, err := store.IsCollectedImagesManaged(ctx, owner, p.ID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	for _, key := range []string{"", state.Slots[1].VariantKey} {
		state, err = store.EditCopyImages(ctx, owner, p.ID, collections.CopyImageEdit{ExpectedRevision: state.Revision, Action: "set_group", VariantKey: key, Slots: &[]collections.CopyImageSelection{{AssetID: b}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.GetOwnProduct(ctx, owner, p.ID)
	if err != nil || !got.ManagedCopyImages || got.MainAssetID == nil || *got.MainAssetID != b || len(got.Images) != 2 || got.Images[0] != p.Images[0] || got.Variants[0].ImageURLs[0] != sources["#0"][0] {
		t.Fatalf("reopen %+v %v", got, err)
	}
	saved, err := store.GetCopyImageState(ctx, owner, p.ID)
	if err != nil || len(saved.Slots) != 2 || *saved.Slots[1].AssetID != b || saved.Slots[1].VariantKey != (*got.ListingFields.Variants)[0].VariantID {
		t.Fatalf("SKU %+v %v", saved, err)
	}
	rows, err := store.ListOwnProducts(ctx, owner, "", collections.OwnProductListFilter{}, 10, 0)
	if err != nil || len(rows) != 1 || rows[0].MainImageURL != nil || rows[0].MainAssetID == nil || *rows[0].MainAssetID != b {
		t.Fatalf("list %+v %v", rows, err)
	}
	if _, err = store.DB.Exec(ctx, "DELETE FROM app.source_products WHERE owner_user_id=$1 AND id=$2", owner, p.SourceProductID); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.IsCollectedImagesManaged(ctx, owner, p.ID); !ok || err != nil {
		t.Fatalf("source removal detached image wall: %v %v", ok, err)
	}
	fields := got.ListingFields
	fields.Variants = &[]collections.ListingVariant{}
	updated, err := store.UpdateOwnProduct(ctx, owner, p.ID, collections.OwnProductEdit{Title: got.Title, ExpectedRevision: got.Revision, ListingFields: &fields})
	if err != nil || updated.MainAssetID == nil || *updated.MainAssetID != b {
		t.Fatal("remove SKU", err)
	}
	after, err := store.GetCopyImageState(ctx, owner, p.ID)
	if err != nil || len(after.Slots) != 1 || after.Slots[0].VariantKey != "" || *after.Slots[0].AssetID != b {
		t.Fatal("removed SKU left stale image references", after, err)
	}
	manual := create("B111119792")
	if _, err = store.AttachCollectedImages(ctx, owner, manual.ID, manual.Revision+1, nil); !errors.Is(err, collections.ErrDraftConflict) {
		t.Fatalf("wrong revision: %v", err)
	}
	wall, err := store.AttachCollectedImages(ctx, owner, manual.ID, manual.Revision, nil)
	if err != nil || len(wall.Slots) != 0 || wall.LocalReady {
		t.Fatalf("manual %+v %v", wall, err)
	}
}
