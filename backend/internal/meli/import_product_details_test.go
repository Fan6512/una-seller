package meli

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func wb06CopyRichLegacy() ImportSource {
	s := wb06CopyLegacyFixture("7e880000-0000-4000-8000-000000000185", "123456", "CBT90", "MLM90")
	s.Legacy.Category = "CBT123"
	s.Legacy.Variations = json.RawMessage(`[]`)
	s.Aliases[0].Item.Title = "Original title"
	s.Aliases[0].Item.Permalink = "https://articulo.mercadolibre.com.mx/MLM90"
	s.Aliases[0].Description = "Original description"
	return s
}

func TestWB06CopyOfficialFieldsAndMultivalue(t *testing.T) {
	s := wb06CopyRichLegacy()
	s.Legacy.Attributes = json.RawMessage(`[
 {"id":"BRAND","value_id":"10","value_name":"Brand","values":[{"id":"10","name":"Brand"}]},
 {"id":"MODEL","values":[{"id":"20","name":"Model A"}]},
 {"id":"GTIN","value_name":"4006381333931"},
 {"id":"MATERIAL","value_name":"Cotton, Polyester","values":[{"id":"31","name":"Cotton"},{"id":"32","name":"Polyester"}]},
 {"id":"COLOR","value_id":"44"}
 ]`)
	got, err := projectImportProduct(s)
	if err != nil {
		t.Fatal(err)
	}
	f := got.Product.ListingFields
	if f.Brand != "Brand" || f.Model != "Model A" || f.GTIN != "4006381333931" || f.CategoryAttributes == nil || len(*f.CategoryAttributes) != 3 {
		t.Fatalf("basic fields: %+v", f)
	}
	multi, missing := false, false
	for _, issue := range got.Review {
		switch issue.Field {
		case "MATERIAL":
			var values []importAttributeValue
			if err := json.Unmarshal([]byte(issue.Values), &values); err != nil || len(values) != 2 || *values[0].ID != "31" || *values[1].ID != "32" {
				t.Fatalf("lost multi-value evidence: %+v %v", issue, err)
			}
			multi = true
		case "COLOR":
			missing = true
		}
	}
	if !multi || !missing {
		t.Fatalf("unrepresented fields silently lost: %+v", got.Review)
	}
	s.Legacy.Attributes = json.RawMessage(`[{"id":"BRAND","value_id":"10","value_name":"Brand","values":[{"id":"99","name":"Brand"}]}]`)
	if _, err := projectImportProduct(s); !errors.Is(err, ErrImportConversionReview) {
		t.Fatalf("contradictory scalar accepted: %v", err)
	}
}

func TestWB06CopyLanguageEvidence(t *testing.T) {
	s := wb06CopyUPFixture("7e880000-0000-4000-8000-000000000185", "123456", "500")
	for i := range s.Variants {
		v := &s.Variants[i]
		v.UP.Category = "CBT123"
		v.UP.Locale, v.UP.FamilyName = "en_US", "Shared product family"
		v.Aliases[0].Item.Title = "Unclassified site title"
		v.Aliases[0].Description = "Unclassified source text"
	}
	s.Variants[0].Aliases[0].Item.Permalink = "https://articulo.mercadolibre.com.mx/MLM11"
	s.Variants[1].Aliases[0].Item.Permalink = "https://produto.mercadolivre.com.br/MLB12"
	es, pt := "Descripción", "Descrição"
	s.Variants[0].Aliases[0].DescriptionEvidence.Translated = &es
	s.Variants[1].Aliases[0].DescriptionEvidence.Translated = &pt
	got, err := projectImportProduct(s)
	if err != nil {
		t.Fatal(err)
	}
	f := got.Product.ListingFields
	if f.Titles.English != "Shared product family" || f.Titles.Spanish != "" || f.Titles.Portuguese != "" ||
		f.Descriptions == nil || f.Descriptions.English != "" || f.Descriptions.Spanish != es || f.Descriptions.Portuguese != pt ||
		f.DescriptionTranslation != nil || got.Product.Title != "Unclassified site title" {
		t.Fatalf("language incorrectly inferred or lost: %+v", f)
	}
	for i := range s.Variants {
		s.Variants[i].UP.Locale = "es-MX"
		s.Variants[i].UP.FamilyName = strings.Repeat("a", 61)
	}
	got, err = projectImportProduct(s)
	if err != nil || got.Product.ListingFields.Titles.Spanish != "" {
		t.Fatalf("regional title limit ignored: %+v %v", got.Product.ListingFields.Titles, err)
	}
	found := false
	for _, issue := range got.Review {
		found = found || issue.Code == "localized_title_review" && issue.Field == "es"
	}
	if !found {
		t.Fatal("overlength title not reported")
	}
}

func TestWB06CopyLegacyPicturePositions(t *testing.T) {
	s := wb06CopyRichLegacy()
	s.Legacy.Pictures = json.RawMessage(`[
 {"id":"p1","secure_url":"https://http2.mlstatic.com/one.jpg","url":"http://example.invalid/one.jpg"},
 {"id":"p2","secure_url":"https://http2.mlstatic.com/two.jpg"},
 {"id":"p3","url":"http://example.invalid/insecure.jpg"}]`)
	s.Legacy.Variations = json.RawMessage(`[
 {"id":9007199254740994,"picture_ids":["p2","p1"]},
 {"id":9007199254740993,"picture_ids":["p1","p3","unknown"]}]`)
	got, err := projectImportProduct(s)
	if err != nil {
		t.Fatal(err)
	}
	want := []importImageSlot{
		{-1, 0, "https://http2.mlstatic.com/one.jpg"}, {-1, 1, "https://http2.mlstatic.com/two.jpg"}, {-1, 2, ""},
		{0, 0, "https://http2.mlstatic.com/one.jpg"}, {0, 1, ""}, {0, 2, ""},
		{1, 0, "https://http2.mlstatic.com/two.jpg"}, {1, 1, "https://http2.mlstatic.com/one.jpg"},
	}
	if !reflect.DeepEqual(got.Images, want) || len(got.Product.Images) != 0 || got.Product.ListingFields.Images != nil ||
		len((*got.Product.ListingFields.Variants)[0].ImageURLs) != 0 || len(got.Product.Variants[1].ImageURLs) != 0 {
		t.Fatalf("wrong slots or source URLs persisted: %+v", got.Images)
	}
	s.Legacy.Variations = json.RawMessage(`[{"id":1,"picture_ids":["p1","p1"]}]`)
	if _, err := projectImportProduct(s); !errors.Is(err, ErrImportConversionReview) {
		t.Fatalf("duplicate picture IDs accepted: %v", err)
	}
}

func TestWB06CopyUPPictureAndParentFacts(t *testing.T) {
	s := wb06CopyUPFixture("7e880000-0000-4000-8000-000000000185", "123456", "500")
	for i := range s.Variants {
		v := &s.Variants[i]
		v.UP.Category = "CBT123"
		v.Aliases[0].Item.Title = "Source title"
		v.UP.Pictures = json.RawMessage(`[{"id":"p1"}]`)
		v.Parents[0].Attributes = json.RawMessage(`[{"id":"BRAND","value_name":"Brand"}]`)
	}
	s.Variants[0].Aliases[0].Item.Permalink = "https://articulo.mercadolibre.com.mx/MLM11"
	s.Variants[1].Aliases[0].Item.Permalink = "https://produto.mercadolivre.com.br/MLB12"
	s.Variants[0].Parents[0].Pictures = json.RawMessage(`[{"id":"p1","secure_url":"https://http2.mlstatic.com/red.jpg"}]`)
	s.Variants[1].Parents[0].Pictures = json.RawMessage(`[{"id":"p1","secure_url":"https://http2.mlstatic.com/blue.jpg"}]`)
	s.Variants[0].Parents[0].SKU = json.RawMessage(`"RED"`)
	s.Variants[1].Parents[0].SKU = json.RawMessage(`"BLUE"`)
	got, err := projectImportProduct(s)
	if err != nil {
		t.Fatal(err)
	}
	want := []importImageSlot{{-1, 0, "https://http2.mlstatic.com/blue.jpg"}, {0, 0, "https://http2.mlstatic.com/red.jpg"}, {1, 0, "https://http2.mlstatic.com/blue.jpg"}}
	if !reflect.DeepEqual(got.Images, want) || got.Product.ListingFields.Brand != "Brand" ||
		(*got.Product.ListingFields.Variants)[0].SellerSKU != "RED" || (*got.Product.ListingFields.Variants)[1].SellerSKU != "BLUE" {
		t.Fatalf("source SKU facts or images mixed: %+v %+v", got.Images, got.Product.ListingFields)
	}
	s.Variants[0].UP.Attributes = json.RawMessage(`[{"id":"BRAND","value_name":"Other"}]`)
	if _, err := projectImportProduct(s); !errors.Is(err, ErrImportConversionReview) {
		t.Fatalf("conflicting global facts accepted: %v", err)
	}
}
