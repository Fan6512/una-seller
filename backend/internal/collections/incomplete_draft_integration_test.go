package collections_test

import (
	"errors"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

func TestIncompleteDraftAndProductSave(t *testing.T) {
	const owner = "2a9c0000-0000-4000-8000-000000000017"
	store, ctx := disposableDB(t, owner)
	t.Cleanup(func() {
		_, _ = store.DB.Exec(ctx, `DELETE FROM app.own_products WHERE owner_user_id=$1`, owner)
	})
	in := inputJSON(t, `{"source_platform":"amazon","source_site":"US","source_url":"https://www.amazon.com/dp/B111111117","title":"Actual source title","collection_status":"partial"}`)
	source, _, err := store.Save(ctx, owner, in)
	if err != nil {
		t.Fatal(err)
	}
	fields := collections.ListingFields{VariantIdentityVersion: 1}
	draft, err := store.SaveWorkingDraft(ctx, owner, source.ID, collections.WorkingDraftInput{Notes: "unfinished", ListingFields: &fields})
	if err != nil || draft.Revision != 1 || draft.ListingFields.Titles.Preferred() != "" || draft.Title != source.Title {
		t.Fatalf("incomplete draft: %+v %v", draft, err)
	}
	read, err := store.GetWorkingDraft(ctx, owner, source.ID)
	if err != nil || read == nil || read.Notes != "unfinished" || read.ListingFields.Titles.Preferred() != "" {
		t.Fatalf("draft readback: %+v %v", read, err)
	}
	if _, err := store.SaveWorkingDraft(ctx, owner, source.ID, collections.WorkingDraftInput{ListingFields: &fields}); !errors.Is(err, collections.ErrDraftConflict) {
		t.Fatalf("stale draft: %v", err)
	}
	product, _, err := store.Promote(ctx, owner, source.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	fields.Variants = &[]collections.ListingVariant{{Attributes: map[string]string{"Color": ""}}}
	updated, err := store.UpdateOwnProduct(ctx, owner, product.ID, collections.OwnProductEdit{Notes: "still unfinished", ExpectedRevision: product.Revision, ListingFields: &fields})
	if err != nil || updated.ListingFields.Titles.Preferred() != "" || updated.Title != product.Title {
		t.Fatalf("incomplete product: %+v %v", updated, err)
	}
	got, err := store.GetOwnProduct(ctx, owner, product.ID)
	if err != nil || got.Notes != "still unfinished" || got.ListingFields.Variants == nil || len(*got.ListingFields.Variants) != 1 || (*got.ListingFields.Variants)[0].Attributes["Color"] != "" {
		t.Fatalf("product readback: %+v %v", got, err)
	}
	if _, err := store.UpdateOwnProduct(ctx, owner, product.ID, collections.OwnProductEdit{ExpectedRevision: product.Revision, ListingFields: &fields}); !errors.Is(err, collections.ErrDraftConflict) {
		t.Fatalf("stale product: %v", err)
	}
}
