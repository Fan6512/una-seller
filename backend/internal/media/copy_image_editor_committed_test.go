package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestCopyImageEditorCommitted(t *testing.T) {
	if os.Getenv("TEST_MEDIA_WORKER_COMMITTED") != "1" {
		t.Skip("requires explicit committed-image CI fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cfg := imageTestConfig(t)
	db := openImageTestDatabase(t, ctx, cfg, newImageTestDatabase(t, ctx, cfg))
	defer db.Close()
	product := seedCommittedImageProduct(t, ctx, db, 3)
	owner := committedImageOwner
	store := &collections.Store{DB: db}
	objects := imageTestObjects()
	data := testStorePNG(t)
	assets := newAssetService(db, committedImageProfile, objects)
	w := &CopyImageWorker{db: db, assets: assets, download: func(context.Context, string) ([]byte, error) { return data, nil }}
	const other = "3b1c0000-0000-4000-8000-0000000000f2"
	const variant = "1234567890abcdef1234567890abcdef"
	const nextVariant = "abcdef1234567890abcdef1234567890"
	if _, err := db.Exec(ctx, "INSERT INTO app.users(id) VALUES($1::uuid)", other); err != nil {
		t.Fatal(err)
	}
	asset, err := assets.SaveOriginal(ctx, owner, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	otherAsset, err := assets.SaveOriginal(ctx, other, bytes.NewReader(data))
	if err != nil || asset == otherAsset {
		t.Fatal("independent owner fixture:", err)
	}
	read := func() collections.CopyImageState {
		t.Helper()
		state, err := store.GetCopyImageState(ctx, owner, product)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	edit := func(in collections.CopyImageEdit) collections.CopyImageState {
		t.Helper()
		out, err := store.EditCopyImages(ctx, owner, product, in)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	slot := func(state collections.CopyImageState, key string, position int) collections.CopyImageSlot {
		t.Helper()
		for _, s := range state.Slots {
			if s.VariantKey == key && s.Position == position {
				return s
			}
		}
		t.Fatalf("missing slot %s/%d", key, position)
		return collections.CopyImageSlot{}
	}
	intp := func(i int) *int { return &i }
	group := func(rev int64, key string, selections ...collections.CopyImageSelection) collections.CopyImageEdit {
		if selections == nil {
			selections = []collections.CopyImageSelection{}
		}
		return collections.CopyImageEdit{ExpectedRevision: rev, VariantKey: key, Action: "set_group", Slots: &selections}
	}
	keep := func(pos int) collections.CopyImageSelection {
		return collections.CopyImageSelection{Position: intp(pos)}
	}
	replace := func(id string) collections.CopyImageSelection { return collections.CopyImageSelection{AssetID: id} }
	updateFields := func(f collections.ListingFields) {
		t.Helper()
		raw, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, "UPDATE app.own_products SET listing_fields=$2::jsonb,revision=revision+1 WHERE id=$1::uuid", product, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	net := "9.50"
	qty := 99
	fields := collections.ListingFields{
		Titles: collections.LocalizedTitles{English: "Copied product"}, Descriptions: &collections.LocalizedDescriptions{English: "A complete description"},
		CategoryID: "CBT123", WeightG: "100", LengthCM: "10", WidthCM: "10", HeightCM: "10",
		SellerSKU: "base", TargetNetProceedsUSD: &net, AvailableQuantity: &qty,
		VariantIdentityVersion: 1,
		Variants:               &[]collections.ListingVariant{{VariantID: variant, SellerSKU: "sku1", TargetNetProceedsUSD: &net, AvailableQuantity: &qty}},
	}
	updateFields(fields)
	if _, err := db.Exec(ctx, `UPDATE app.meli_copy_tasks SET review='[{"Code":"attribute_requires_review","Field":"COLOR","Variant":0}]',
 image_plan='[{"VariantID":"","Position":3,"URL":""}]',copy_slots_initialized=false WHERE product_id=$1::uuid`, product); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	if missing := slot(read(), "", 3); missing.ErrorCode != "source_missing" || missing.AssetID != nil || missing.CanRetry {
		t.Fatalf("unresolved migration slot: %+v", missing)
	}
	// Hold two distinct leases; replacing only the first must not invalidate
	// the second or any unrelated product edit.
	first, err := w.claim(ctx)
	if err != nil || first.position != 0 {
		t.Fatal("first claim:", err)
	}
	second, err := w.claim(ctx)
	if err != nil || second.position != 1 {
		t.Fatal("second claim:", err)
	}
	current := read()
	if _, err := store.GetCopyImageState(ctx, other, product); !errors.Is(err, collections.ErrNotFound) {
		t.Fatal("cross-owner read:", err)
	}
	if _, err := store.EditCopyImages(ctx, other, product, group(current.Revision, "", replace(otherAsset))); !errors.Is(err, collections.ErrNotFound) {
		t.Fatal("cross-owner edit:", err)
	}
	if _, err := store.EditCopyImages(ctx, owner, product, group(current.Revision, "", replace(otherAsset))); !errors.Is(err, collections.ErrCopyImageEditInvalid) {
		t.Fatal("cross-owner asset accepted:", err)
	}
	out := edit(group(current.Revision, "", replace(asset), keep(1), keep(2), keep(3)))
	if out.Revision != current.Revision+1 || slot(out, "", 0).State != "ready" || slot(out, "", 1).State != "pending" {
		t.Fatal("replace did not preserve unrelated slot")
	}
	if err := w.finish(ctx, first, &asset, "", false); err == nil {
		t.Fatal("replaced slot accepted stale lease")
	}
	if _, err := store.EditCopyImages(ctx, owner, product, group(current.Revision, "", keep(1))); !errors.Is(err, collections.ErrDraftConflict) {
		t.Fatal("stale editor revision accepted:", err)
	}
	// Ordinary edit of a non-image field: a pending slot still finishes.
	p, err := store.GetOwnProduct(ctx, owner, product)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateOwnProduct(ctx, owner, product, collections.OwnProductEdit{
		Title: p.Title, Description: p.Description, Notes: "unrelated edit", ExpectedRevision: p.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.finish(ctx, second, &asset, "", false); err != nil {
		t.Fatal("unrelated edit invalidated image lease:", err)
	}
	third, err := w.claim(ctx)
	if err != nil || third.position != 2 {
		t.Fatal("third claim:", err)
	}
	if err := w.finish(ctx, third, nil, "download_retry", false); err != nil {
		t.Fatal(err)
	}
	current = read()
	if !slot(current, "", 2).CanRetry {
		t.Fatal("failed slot not retryable")
	}
	out = edit(collections.CopyImageEdit{ExpectedRevision: current.Revision, Action: "retry", Position: intp(2)})
	if s := slot(out, "", 2); s.State != "pending" || s.Attempts != 0 || s.ErrorCode != "" {
		t.Fatalf("retry did not reset only selected slot: %+v", s)
	}
	if _, err := store.EditCopyImages(ctx, owner, product, collections.CopyImageEdit{ExpectedRevision: out.Revision, Action: "retry", Position: intp(3)}); !errors.Is(err, collections.ErrCopyImageEditInvalid) {
		t.Fatal("missing source retry accepted:", err)
	}
	third, err = w.claim(ctx)
	if err != nil || third.position != 2 {
		t.Fatal("retried claim:", err)
	}
	if err := w.finish(ctx, third, &asset, "", false); err != nil {
		t.Fatal(err)
	}
	// Reorder and delete the unresolved slot; original source review stays
	// immutable and repeat Apply cannot resurrect a removed coordinate.
	current = read()
	out = edit(group(current.Revision, "", keep(2), keep(0), keep(1)))
	if len(out.Slots) != 3 || slot(out, "", 0).AssetID == nil || out.LocalReady {
		t.Fatal("reorder/delete or missing variant readiness invalid")
	}
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	if len(read().Slots) != 3 {
		t.Fatal("repeat migration resurrected deleted unresolved slot")
	}
	out = edit(group(read().Revision, variant, replace(asset)))
	if out.LocalReady || !slices.Contains(out.Reasons, "source_review_required") {
		t.Fatalf("non-image review bypassed: %+v", out.Reasons)
	}
	out = edit(collections.CopyImageEdit{ExpectedRevision: out.Revision, Action: "confirm_review"})
	if !out.LocalReady || !out.PublicationBlocked || !out.ReviewConfirmed {
		t.Fatalf("expected local readiness only: %+v", out)
	}
	// A generic editor cannot inject an unsigned URL. Trigger rolls back both
	// fields and revision. Test with real store validation/normalization.
	p, err = store.GetOwnProduct(ctx, owner, product)
	if err != nil {
		t.Fatal(err)
	}
	f := p.ListingFields
	f.Images = &[]collections.Image{{URL: "https://example.invalid/unverified.png", Type: "main"}}
	_, err = store.UpdateOwnProduct(ctx, owner, product, collections.OwnProductEdit{
		Title: p.Title, Description: p.Description, Notes: p.Notes, ListingFields: &f, ExpectedRevision: p.Revision,
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "copy_product_managed_images" || read().Revision != p.Revision {
		t.Fatalf("legacy raw image bypass: %v", err)
	}
	// SKU removal cancels old pending slot, and new SKU has no inherited
	// images. This simulates a saved SKU membership change on the same row.
	if _, err := db.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,variant_key,position,source_url)
 VALUES($1::uuid,$2::uuid,$3,1,'https://http2.mlstatic.com/removed.jpg')`, owner, product, variant); err != nil {
		t.Fatal(err)
	}
	old, err := w.claim(ctx)
	if err != nil || old.variant != variant {
		t.Fatal("variant claim:", err)
	}
	fields.Variants = &[]collections.ListingVariant{{VariantID: nextVariant, SellerSKU: "sku2", TargetNetProceedsUSD: &net, AvailableQuantity: &qty}}
	updateFields(fields)
	if err := w.finish(ctx, old, &asset, "", false); err == nil {
		t.Fatal("removed SKU accepted stale image")
	}
	current = read()
	if current.LocalReady || current.ReviewConfirmed || len(current.Slots) != 3 || !slices.Contains(current.Reasons, "images_not_ready") {
		t.Fatalf("SKU membership/readiness not recomputed: %+v", current)
	}
	out = edit(group(current.Revision, nextVariant, replace(asset)))
	out = edit(collections.CopyImageEdit{ExpectedRevision: out.Revision, Action: "confirm_review"})
	if !out.LocalReady || !out.PublicationBlocked {
		t.Fatalf("replacement SKU readiness: %+v", out)
	}
	out = edit(group(out.Revision, "", keep(1), keep(2)))
	if !out.LocalReady {
		t.Fatal("removing optional image invalidated valid gallery")
	}
	out = edit(group(out.Revision, ""))
	if out.LocalReady || !slices.Contains(out.Reasons, "images_not_ready") || !out.PublicationBlocked {
		t.Fatal("empty gallery considered ready")
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM app.media_assets WHERE owner_user_id=$1::uuid", owner).Scan(&count); err != nil || count != 1 {
		t.Fatalf("editing deleted or duplicated immutable asset: %d %v", count, err)
	}
	if _, err := w.claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("removed/replaced slots reclaimed:", err)
	}
	t.Log("PASS: committed copy image editing, exact slot fencing, owner/CAS, retry, unresolved migration, SKU pruning, dynamic local readiness and preserved final publication gate")
}

func TestCopyImageInitializationMigration(t *testing.T) {
	if os.Getenv("TEST_MEDIA_WORKER_COMMITTED") != "1" {
		t.Skip("requires explicit committed-image CI fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cfg := imageTestConfig(t)
	db := openImageTestDatabase(t, ctx, cfg, newImageTestDatabase(t, ctx, cfg))
	defer db.Close()
	product := seedCommittedImageProduct(t, ctx, db, 1)
	owner := committedImageOwner
	store := &collections.Store{DB: db}
	worker := &CopyImageWorker{db: db}
	var task string
	// Simulate a pre-0041 in-flight task with an uninitialized slot flag.
	// Its legacy completion will omit the trailing missing source.
	if err := db.QueryRow(ctx, `UPDATE app.meli_copy_tasks SET state='running',product_id=NULL,finished_at=NULL,
 copy_slots_initialized=false,lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '10 minutes'
 WHERE product_id=$1::uuid RETURNING id::text`, product).Scan(&task); err != nil {
		t.Fatal(err)
	}
	// A newly queued task must also default to false.
	var queued bool
	if err := db.QueryRow(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id)
 VALUES($1::uuid,gen_random_uuid(),gen_random_uuid(),'123','456','MLB','remote','MLB456')
 RETURNING copy_slots_initialized`, owner).Scan(&queued); err != nil || queued {
		t.Fatalf("queued task initialized: %t %v", queued, err)
	}
	const constraint = "media_refs_source_state_v2_check"
	const oidSQL = `SELECT oid::text,convalidated FROM pg_constraint
 WHERE conrelid='app.media_refs'::regclass AND conname=$1`
	var before, after string
	var valid bool
	if err := db.QueryRow(ctx, oidSQL, constraint).Scan(&before, &valid); err != nil || !valid {
		t.Fatal("initial source constraint:", err)
	}
	apply := func() {
		t.Helper()
		if err := migrations.Apply(ctx, db); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(ctx, oidSQL, constraint).Scan(&after, &valid); err != nil || !valid || before != after {
			t.Fatalf("source CHECK rebuilt: %s -> %s valid=%t %v", before, after, valid, err)
		}
	}
	apply()
	var premature int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_tasks WHERE copy_slots_initialized").Scan(&premature); err != nil || premature != 0 {
		t.Fatalf("migration initialized noncompleted tasks: %d %v", premature, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='completed',product_id=$2::uuid,
 finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL,
 image_plan='[{"VariantID":"","Position":0,"URL":"https://http2.mlstatic.com/image-0.jpg"},{"VariantID":"","Position":1,"URL":""}]'
 WHERE id=$1::uuid`, task, product); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetCopyImageState(ctx, owner, product); !errors.Is(err, collections.ErrNotFound) {
		t.Fatal("old completion appeared initialized:", err)
	}
	if _, err := worker.claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("old completion was claimable before backfill:", err)
	}
	apply()
	state, err := store.GetCopyImageState(ctx, owner, product)
	if err != nil || len(state.Slots) != 2 || state.Slots[1].ErrorCode != "source_missing" || state.LocalReady {
		t.Fatalf("legacy trailing slot not recovered: %+v %v", state, err)
	}
	claim, err := worker.claim(ctx)
	if err != nil || claim.position != 0 {
		t.Fatalf("initialized source not claimable: %+v %v", claim, err)
	}
	keep := 0
	desired := []collections.CopyImageSelection{{Position: &keep}}
	if _, err := store.EditCopyImages(ctx, owner, product, collections.CopyImageEdit{
		ExpectedRevision: state.Revision, Action: "set_group", Slots: &desired,
	}); err != nil {
		t.Fatal(err)
	}
	apply()
	state, err = store.GetCopyImageState(ctx, owner, product)
	if err != nil || len(state.Slots) != 1 {
		t.Fatalf("deleted source slot revived: %+v %v", state, err)
	}
	if err := db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_tasks WHERE state='queued' AND copy_slots_initialized").Scan(&premature); err != nil || premature != 0 {
		t.Fatalf("queued task changed: %d %v", premature, err)
	}
	t.Log("PASS: stable CHECK OID, default false, legacy completion fenced, trailing missing slot backfilled once")
}
