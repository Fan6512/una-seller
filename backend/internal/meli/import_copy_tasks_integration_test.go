package meli

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWB06CopyTaskAtomicInsert(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	const request = "aa000000-0000-4000-8000-000000000001"
	first, err := s.enqueueCopyTask(ctx, owner, store, request, scope, "MLB12")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.enqueueCopyTask(ctx, owner, store, request, scope, "MLB12")
	if err != nil || again.ID != first.ID {
		t.Fatalf("request not idempotent: %+v %v", again, err)
	}
	if _, err := s.enqueueCopyTask(ctx, owner, store, request, scope, "MLB13"); !errors.Is(err, ErrCopyRequestConflict) {
		t.Fatalf("request key reused for different input: %v", err)
	}
	c, err := s.claimCopyTask(ctx)
	if err != nil || c.ID != first.ID {
		t.Fatalf("claim: %+v %v", c, err)
	}
	row, _, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	source := wb06CopyUPFixture(owner, merchant, "500")
	for i := range source.Variants {
		v := &source.Variants[i]
		v.UP.Category = "CBT123"
		v.Aliases[0].Item.Title = "Independent copy"
		v.UP.Pictures = json.RawMessage(`[{"id":"source-picture","secure_url":"https://http2.mlstatic.com/image.jpg"}]`)
	}
	source.Variants[0].Aliases[0].Item.Permalink = "https://articulo.mercadolibre.com.mx/MLM11"
	source.Variants[1].Aliases[0].Item.Permalink = "https://produto.mercadolivre.com.br/MLB12"
	candidate, err := projectImportProduct(source)
	if err != nil {
		t.Fatal(err)
	}
	// Fail after the product INSERT: malformed slot must roll back the
	// product together with its task outcome.
	invalid := candidate
	invalid.Images = append([]importImageSlot{}, candidate.Images...)
	invalid.Images = append(invalid.Images, importImageSlot{Variant: 999, Position: 0})
	if _, err := s.completeCopyTask(ctx, c, row, invalid); !errors.Is(err, ErrImportConversionReview) {
		t.Fatalf("bad slot accepted: %v", err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid`, owner).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial product leaked: %d %v", count, err)
	}
	// Projection is used by value but its variant slice is mutable; rebuild
	// it after the failed attempt, as a fresh worker would.
	candidate, err = projectImportProduct(source)
	if err != nil {
		t.Fatal(err)
	}
	product, err := s.completeCopyTask(ctx, c, row, candidate)
	if err != nil || product == "" {
		t.Fatalf("complete: %q %v", product, err)
	}
	if _, err := s.completeCopyTask(ctx, c, row, candidate); !errors.Is(err, errCopyLeaseLost) {
		t.Fatalf("stale lease could repeat insert: %v", err)
	}
	var state string
	var blocked bool
	var plan, listing []byte
	if err := db.QueryRow(ctx, `SELECT t.state,t.publication_blocked,t.image_plan,p.listing_fields
 FROM app.meli_copy_tasks t JOIN app.own_products p ON p.id=t.product_id AND p.owner_user_id=t.owner_user_id
 WHERE t.id=$1::uuid`, c.ID).Scan(&state, &blocked, &plan, &listing); err != nil {
		t.Fatal(err)
	}
	var slots []copyPendingImage
	var f struct {
		Variants []struct {
			ID       string `json:"variant_id"`
			Quantity *int   `json:"available_quantity"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(plan, &slots); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(listing, &f); err != nil {
		t.Fatal(err)
	}
	if state != "completed" || !blocked || len(f.Variants) != 2 || len(slots) != 3 ||
		len(f.Variants[0].ID) != 32 || f.Variants[0].ID == f.Variants[1].ID ||
		f.Variants[0].Quantity == nil || *f.Variants[0].Quantity != 99 ||
		slots[1].VariantID != f.Variants[0].ID || slots[2].VariantID != f.Variants[1].ID {
		t.Fatalf("invalid atomic result: %s %t %+v %+v", state, blocked, slots, f)
	}
	again, err = s.enqueueCopyTask(ctx, owner, store, request, scope, "MLB12")
	if err != nil || again.ProductID == nil || *again.ProductID != product || again.State != "completed" {
		t.Fatalf("completed replay: %+v %v", again, err)
	}
	const secondRequest = "aa000000-0000-4000-8000-000000000002"
	second, err := s.enqueueCopyTask(ctx, owner, store, secondRequest, scope, "MLB12")
	if err != nil || second.ID == first.ID {
		t.Fatalf("new explicit copy blocked: %+v %v", second, err)
	}
	c2, err := s.claimCopyTask(ctx)
	if err != nil || c2.ID != second.ID {
		t.Fatal(err)
	}
	if ok, err := s.cancelCopyTask(ctx, owner, c2.ID); err != nil || !ok {
		t.Fatalf("cancel: %t %v", ok, err)
	}
	if _, err := s.completeCopyTask(ctx, c2, row, candidate); !errors.Is(err, errCopyLeaseLost) {
		t.Fatalf("cancelled claim committed: %v", err)
	}
	if _, err := s.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("terminal task reclaimed: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid`, owner).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unexpected products: %d %v", count, err)
	}
}
