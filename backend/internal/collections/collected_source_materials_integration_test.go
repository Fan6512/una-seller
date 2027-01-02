package collections_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestCollectedSourceMaterialsPG17(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000009850"
	const other = "2a9c0000-0000-4000-8000-000000009851"
	store, ctx := disposableDB(t, owner)
	t.Cleanup(func() {
		for _, user := range []string{owner, other} {
			_, _ = store.DB.Exec(ctx, "DELETE FROM app.own_products WHERE owner_user_id=$1", user)
			_, _ = store.DB.Exec(ctx, "DELETE FROM app.source_products WHERE owner_user_id=$1", user)
			_, _ = store.DB.Exec(ctx, "DELETE FROM app.users WHERE id=$1", user)
		}
	})
	save := func(user, code, fields string) collections.Product {
		in := inputJSON(t, `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/`+code+`","title":"Source title","collection_status":"complete"`+fields+`}`)
		p, _, err := store.Save(ctx, user, in)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	promote := func(source collections.Product, rev int64) collections.OwnProduct {
		p, _, err := store.Promote(ctx, owner, source.ID, rev)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	read := func(id string) collections.OwnProduct {
		p, err := store.GetOwnProduct(ctx, owner, id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	assertSource := func(p collections.OwnProduct, provenance, description string, points []string) {
		t.Helper()
		m := p.CollectedSourceMaterials
		if m == nil || m.Provenance != provenance || m.Description == nil || *m.Description != description || !reflect.DeepEqual(m.BulletPoints, points) {
			t.Fatalf("wrong source evidence: %+v", m)
		}
	}
	src := save(owner, "B111119850", `,"description":"Raw source description","bullet_points":["Raw point one","Raw point two","Raw point three","Raw point four","Raw point five"]`)
	originalPoints := []string{"Raw point one", "Raw point two", "Raw point three", "Raw point four", "Raw point five"}
	draft, err := store.SaveWorkingDraft(ctx, owner, src.ID, collections.WorkingDraftInput{Title: "Edited title", Description: "Edited working draft", ExpectedRevision: 0})
	if err != nil {
		t.Fatal(err)
	}
	p := promote(src, draft.Revision)
	if p.Description != "Edited working draft" {
		t.Fatalf("working description lost: %q", p.Description)
	}
	assertSource(p, "promotion_snapshot", "Raw source description", originalPoints)
	edited, err := store.UpdateOwnProduct(ctx, owner, p.ID, collections.OwnProductEdit{Title: "New title", Description: "New merchant copy", ExpectedRevision: p.Revision})
	if err != nil || edited.Revision != p.Revision+1 || edited.Description != "New merchant copy" {
		t.Fatalf("edit: %+v %v", edited, err)
	}
	assertSource(edited, "promotion_snapshot", "Raw source description", originalPoints)
	save(owner, "B111119850", `,"description":"Recaptured source","bullet_points":["Different point"]`)
	assertSource(read(p.ID), "promotion_snapshot", "Raw source description", originalPoints)
	if err = store.Delete(ctx, owner, src.ID); err != nil {
		t.Fatal(err)
	}
	afterDelete := read(p.ID)
	if afterDelete.SourceProductID != nil {
		t.Fatal("source reference was not cleared")
	}
	assertSource(afterDelete, "promotion_snapshot", "Raw source description", originalPoints)
	if _, err = store.GetOwnProduct(ctx, other, p.ID); !errors.Is(err, collections.ErrNotFound) {
		t.Fatalf("other owner read: %v", err)
	}

	fresh := save(owner, "B111119855", `,"description":"Captured plain text","bullet_points":["One","Two","Three","Four","Five","Six"]`)
	longTitle := strings.Repeat("a", 75)
	if _, err = store.DB.Exec(ctx, "UPDATE app.source_products SET title=$1 WHERE id=$2 AND owner_user_id=$3", longTitle, fresh.ID, owner); err != nil {
		t.Fatal(err)
	}
	freshOwn := promote(fresh, 0)
	if freshOwn.ListingFields.Titles.English != longTitle || freshOwn.ListingFields.Descriptions == nil ||
		freshOwn.ListingFields.Descriptions.English != "Captured plain text" || len(freshOwn.ListingFields.BulletPoints) != 6 {
		t.Fatal("first promotion did not preserve complete eligible draft text")
	}
	clearSource := save(owner, "B111119856", `,"description":"Source description","bullet_points":["Point"]`)
	clearFields := collections.ListingFields{Descriptions: &collections.LocalizedDescriptions{}, BulletPoints: []string{}}
	clearDraft, err := store.SaveWorkingDraft(ctx, owner, clearSource.ID, collections.WorkingDraftInput{Title: "Source title", Description: "Source description", ListingFields: &clearFields})
	if err != nil {
		t.Fatal(err)
	}
	clearOwn := promote(clearSource, clearDraft.Revision)
	if clearOwn.ListingFields.Titles.Preferred() != "" || clearOwn.ListingFields.Descriptions == nil ||
		clearOwn.ListingFields.Descriptions.English != "" || len(clearOwn.ListingFields.BulletPoints) != 0 {
		t.Fatal("explicit empty working copy overwritten")
	}
	invalid := save(owner, "B111119857", `,"description":"<b>raw markup</b>","bullet_points":["valid point","<b>invalid point</b>"]`)
	invalidOwn := promote(invalid, 0)
	if invalidOwn.ListingFields.Descriptions != nil || len(invalidOwn.ListingFields.BulletPoints) != 0 ||
		invalidOwn.CollectedSourceMaterials == nil || len(invalidOwn.CollectedSourceMaterials.BulletPoints) != 2 {
		t.Fatal("invalid source was truncated, accepted, or lost")
	}

	oversize := strings.Repeat("Long raw source ", 1300)
	longSource := save(owner, "B111119858", "")
	if _, err = store.DB.Exec(ctx, "UPDATE app.source_products SET description=$1 WHERE id=$2 AND owner_user_id=$3", oversize, longSource.ID, owner); err != nil {
		t.Fatal(err)
	}
	longOwn := promote(longSource, 0)
	if longOwn.Description != "" || longOwn.ListingFields.Descriptions != nil ||
		longOwn.CollectedSourceMaterials == nil || longOwn.CollectedSourceMaterials.Description == nil ||
		*longOwn.CollectedSourceMaterials.Description != oversize {
		t.Fatal("oversized raw description did not survive promotion without populating editable fields")
	}

	legacySrc := save(owner, "B111119852", `,"description":"Legacy current source","bullet_points":["Current point"]`)
	legacy := promote(legacySrc, 0)
	if _, err = store.DB.Exec(ctx, "UPDATE app.own_products SET collected_source_materials=NULL,description='Merchant-edited legacy' WHERE id=$1 AND owner_user_id=$2", legacy.ID, owner); err != nil {
		t.Fatal(err)
	}
	assertSource(read(legacy.ID), "current_source", "Legacy current source", []string{"Current point"})
	save(owner, "B111119852", `,"description":"Latest recapture","bullet_points":["Latest point"]`)
	assertSource(read(legacy.ID), "current_source", "Latest recapture", []string{"Latest point"})
	if err = store.Delete(ctx, owner, legacySrc.ID); err != nil {
		t.Fatal(err)
	}
	if q := read(legacy.ID); q.CollectedSourceMaterials != nil || q.Description != "Merchant-edited legacy" {
		t.Fatal("lost historical source must not use draft")
	}

	// A malformed historical link to someone else's source must not reveal it.
	foreignSource := save(other, "B111119853", `,"description":"Another owner's description","bullet_points":["Foreign point"]`)
	var independent string
	if err = store.DB.QueryRow(ctx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title,description)
		VALUES($1,'amazon','US','https://example.invalid/copy','Independent product','Independent product','Private editable draft') RETURNING id::text`, owner).Scan(&independent); err != nil {
		t.Fatal(err)
	}
	if read(independent).CollectedSourceMaterials != nil {
		t.Fatal("non-collected product exposed draft as source")
	}
	if _, err = store.DB.Exec(ctx, "UPDATE app.own_products SET source_product_id=$1 WHERE id=$2 AND owner_user_id=$3", foreignSource.ID, independent, owner); err != nil {
		t.Fatal(err)
	}
	if read(independent).CollectedSourceMaterials != nil {
		t.Fatal("foreign source evidence exposed")
	}
	// An empty captured source is not a historical row; no subsequent recapture can replace it.
	empty := save(owner, "B111119854", "")
	emptyProduct := promote(empty, 0)
	m := emptyProduct.CollectedSourceMaterials
	if m == nil || m.Provenance != "promotion_snapshot" || m.Description != nil || len(m.BulletPoints) != 0 {
		t.Fatalf("empty snapshot: %+v", m)
	}
	save(owner, "B111119854", `,"description":"Later content","bullet_points":["Later point"]`)
	m = read(emptyProduct.ID).CollectedSourceMaterials
	if m == nil || m.Description != nil || len(m.BulletPoints) != 0 || m.Provenance != "promotion_snapshot" {
		t.Fatalf("empty snapshot overwritten: %+v", m)
	}

	// Migration replays do not hydrate historical or independent rows.
	if err = migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal(err)
	}
	assertSource(read(p.ID), "promotion_snapshot", "Raw source description", originalPoints)
	if read(legacy.ID).CollectedSourceMaterials != nil {
		t.Fatal("replay invented historical source")
	}
	items, err := store.ListOwnProducts(ctx, owner, "", collections.OwnProductListFilter{}, 24, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(items)
	if err != nil || strings.Contains(string(b), "collected_source_materials") || strings.Contains(string(b), "Raw source description") {
		t.Fatal("source leaked in product list")
	}
}
