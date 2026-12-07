package meli

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestWB06ConvertCurrentFamilyOnly(t *testing.T) {
	owner := "7e880000-0000-4000-8000-000000000185"
	source := wb06UPSource(owner, "123456", "500")
	for i := range source.Variants {
		v := &source.Variants[i]
		v.UP.Category = "CBT123"
		v.Parents[0].Category = "CBT123"
		v.Aliases[0].Item.Title = "Official title"
		v.Aliases[0].Description = "Official description"
		v.Aliases[0].Item.Price = json.RawMessage(`39.90`)
		v.Aliases[0].Item.Currency = json.RawMessage(`"USD"`)
		v.UP.Pictures = json.RawMessage(`[{"id":"source-picture"}]`)
	}
	source.Variants[0].Aliases[0].Item.Permalink = "https://articulo.mercadolibre.com.mx/MLM11"
	source.Variants[1].Aliases[0].Item.Permalink = "https://produto.mercadolivre.com.br/MLB12"
	source.Variants[0].UP.Attributes = json.RawMessage(`[{"id":"BRAND","value_name":"Brand"},{"id":"COLOR","value_id":"1","value_name":"Red"},{"id":"SELLER_SKU","value_name":"A"}]`)
	source.Variants[1].UP.Attributes = json.RawMessage(`[{"id":"BRAND","value_name":"Brand"},{"id":"COLOR","value_id":"2","value_name":"Blue"},{"id":"SELLER_SKU","value_name":"B"}]`)
	got, err := convertImportProduct(source)
	if err != nil {
		t.Fatal(err)
	}
	f := got.Product.ListingFields
	if !reflect.DeepEqual(got.VariantIDs, []string{"U1", "U2"}) || f.Variants == nil || len(*f.Variants) != 2 ||
		(*f.Variants)[0].SellerSKU != "A" || (*f.Variants)[1].Attributes["COLOR"] != "Blue" ||
		f.CategoryID != "CBT123" || f.CategoryAttributes == nil || len(*f.CategoryAttributes) != 1 {
		t.Fatalf("wrong converted projection: %+v", f)
	}
	if got.Product.SourceSite != "MLB" || got.Product.Price != nil || got.Product.Currency != nil ||
		f.TargetNetProceedsUSD != nil || f.AvailableQuantity != nil || len(got.Product.Images) != 0 ||
		(*f.Variants)[0].Price != "" || (*f.Variants)[0].AvailableQuantity != nil || f.Titles.Preferred() != "" {
		t.Fatalf("invented target values or localized text: %+v", got.Product)
	}
	if string(got.Source.Variants[0].Aliases[0].Item.Price) != "39.90" || len(got.Source.Variants[0].UP.Pictures) == 0 {
		t.Fatal("source reference evidence lost")
	}
	// Editing the projected evidence must not mutate the original sealed read.
	got.Source.Variants[0].Aliases[0].Item.Title = "Edited reference"
	if source.Variants[0].Aliases[0].Item.Title != "Official title" {
		t.Fatal("converted evidence aliases the original read")
	}
	// Same canonical projection regardless of source read order.
	source.Variants[0], source.Variants[1] = source.Variants[1], source.Variants[0]
	reordered, err := convertImportProduct(source)
	if err != nil || !reflect.DeepEqual(got.Product, reordered.Product) || !reflect.DeepEqual(got.VariantIDs, reordered.VariantIDs) {
		t.Fatalf("conversion order dependent: %v", err)
	}
	// A removed historical member is never converted into a new SKU.
	source.Variants = source.Variants[1:]
	source.Migration = wb06CompletedMigration("CBT90")
	source.HistoricalMembers = []ImportHistoricalMember{{
		UP:     ImportSourceUP{ID: "U2", Seller: "123456", Family: "500"},
		Parent: ImportSourceItem{ID: "CBT12", Site: "CBT", Seller: "123456", Status: "closed", Siteless: "U2"},
	}}
	shrunk, err := convertImportProduct(source)
	if err != nil || !reflect.DeepEqual(shrunk.VariantIDs, []string{"U1"}) || len(*shrunk.Product.ListingFields.Variants) != 1 {
		t.Fatalf("historical SKU converted: %+v %v", shrunk.VariantIDs, err)
	}
}

func TestWB06ConvertLegacyVariationEvidence(t *testing.T) {
	source := wb06LegacySource("7e880000-0000-4000-8000-000000000185", "123456", "CBT90", "MLM90")
	source.Legacy.Category = "CBT123"
	source.Legacy.Variations = json.RawMessage(`[{"id":9007199254740993,"seller_custom_field":"A","attribute_combinations":[{"id":"COLOR","value_name":"Red"}],"available_quantity":123,"price":44.5}]`)
	source.Aliases[0].Item.Title = "Source title"
	source.Aliases[0].Item.Permalink = "https://articulo.mercadolibre.com.mx/MLM90"
	source.Aliases[0].Description = "Source description"
	got, err := convertImportProduct(source)
	if err != nil || !reflect.DeepEqual(got.VariantIDs, []string{"9007199254740993"}) {
		t.Fatalf("legacy conversion lost exact variation ID: %+v %v", got.VariantIDs, err)
	}
	v := (*got.Product.ListingFields.Variants)[0]
	if v.SellerSKU != "A" || v.Attributes["COLOR"] != "Red" || v.AvailableQuantity != nil || v.Price != "" {
		t.Fatalf("incorrect legacy variant: %+v", v)
	}
	source.Aliases[0].Item.Permalink = "https://mercadolibre.com.mx.example.invalid/fake"
	if _, err := convertImportProduct(source); !errors.Is(err, ErrImportConversionReview) {
		t.Fatalf("unverified permalink accepted: %v", err)
	}
}
