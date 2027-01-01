package collections

import (
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"slices"
	"testing"
)

func TestCopyImageLocalReadiness(t *testing.T) {
	qty, net := 0, "2.00"
	id := "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	f := ListingFields{
		Titles: LocalizedTitles{English: "Product"}, Descriptions: &LocalizedDescriptions{English: "Description"},
		CategoryID: "CBT123", SellerSKU: "base", WeightG: "100", LengthCM: "5", WidthCM: "5", HeightCM: "5",
		TargetNetProceedsUSD: &net, AvailableQuantity: &qty,
	}
	ready := []CopyImageSlot{{Position: 0, State: "ready", AssetID: &id, AssetBytes: publication.MaxPictureBytes}}
	if reasons := copyImageReadiness(f, ready, true); len(reasons) != 0 {
		t.Fatalf("valid zero inventory draft: %v", reasons)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*ListingFields)
		slots  []CopyImageSlot
		review bool
		reason string
	}{
		{"oversize original", func(*ListingFields) {}, []CopyImageSlot{{Position: 0, State: "ready", AssetID: &id, AssetBytes: publication.MaxPictureBytes + 1}}, true, "image_too_large"},
		{"missing main", func(*ListingFields) {}, nil, true, "images_not_ready"},
		{"pending", func(*ListingFields) {}, []CopyImageSlot{{Position: 0, State: "pending"}}, true, "images_not_ready"},
		{"gap", func(*ListingFields) {}, []CopyImageSlot{{Position: 1, State: "ready", AssetID: &id}}, true, "images_not_ready"},
		{"duplicate asset", func(*ListingFields) {}, []CopyImageSlot{{Position: 0, State: "ready", AssetID: &id}, {Position: 1, State: "ready", AssetID: &id}}, true, "images_not_ready"},
		{"review", func(*ListingFields) {}, ready, false, "source_review_required"},
		{"missing net", func(f *ListingFields) { f.TargetNetProceedsUSD = nil }, ready, true, "sku_price_or_stock_missing"},
		{"missing copy", func(f *ListingFields) { f.Descriptions = nil }, ready, true, "copy_missing"},
		{"Spanish only", func(f *ListingFields) {
			f.Titles = LocalizedTitles{Spanish: "Producto"}
			f.Descriptions = &LocalizedDescriptions{Spanish: "Descripcion"}
		}, ready, true, "copy_missing"},
		{"Portuguese only", func(f *ListingFields) {
			f.Titles = LocalizedTitles{Portuguese: "Produto"}
			f.Descriptions = &LocalizedDescriptions{Portuguese: "Descricao"}
		}, ready, true, "copy_missing"},
		{"missing English description", func(f *ListingFields) {
			f.Descriptions = &LocalizedDescriptions{Spanish: "Descripcion"}
		}, ready, true, "copy_missing"},
		{"missing English title", func(f *ListingFields) {
			f.Titles = LocalizedTitles{Portuguese: "Produto"}
		}, ready, true, "copy_missing"},
		{"missing category", func(f *ListingFields) { f.CategoryID = "" }, ready, true, "category_missing"},
		{"missing dimensions", func(f *ListingFields) { f.LengthCM = "" }, ready, true, "package_missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft := f
			tc.mutate(&draft)
			if reasons := copyImageReadiness(draft, tc.slots, tc.review); !slices.Contains(reasons, tc.reason) {
				t.Fatalf("missing reason %s: %v", tc.reason, reasons)
			}
		})
	}
}
