package httpapi

import "testing"

func TestParseProductGroupAIEnglishRejectsSellingPoints(t *testing.T) {
	valid := `{"description":"A practical organizer for everyday storage.\n\nUse it to keep small tools together."}`
	got, ok := parseProductGroupAIEnglish(valid)
	if !ok || got.Description == "" {
		t.Fatalf("valid group description rejected: %+v", got)
	}
	withSellingPoints := `{"description":"A practical organizer.","selling_points":["Durable"]}`
	if _, ok := parseProductGroupAIEnglish(withSellingPoints); ok {
		t.Fatal("group AI must reject selling_points and unknown response fields")
	}
	withMarkup := `{"description":"<b>Unverified</b> product description"}`
	if _, ok := parseProductGroupAIEnglish(withMarkup); ok {
		t.Fatal("group AI description must remain plain text")
	}
	withContact := `{"description":"Contact seller at support@example.com for details"}`
	if _, ok := parseProductGroupAIEnglish(withContact); ok {
		t.Fatal("group AI description must reject contact details")
	}
}

func TestParseProductGroupAITitlesAndTranslations(t *testing.T) {
	titles := `{"titles":{"en":"Stainless Steel Kitchen Storage Rack","es":"Estante Organizador De Cocina","pt":"Prateleira Organizadora De Cozinha"}}`
	if _, ok := parseAICopyTitles(titles); !ok {
		t.Fatal("valid three-language member titles rejected")
	}
	source := "A 30 cm organizer for kitchen tools.\n\nThe package includes one rack."
	translation := `{"es":"Un organizador de 30 cm para utensilios de cocina.\n\nEl paquete incluye una estantería.","pt":"Um organizador de 30 cm para utensílios de cozinha.\n\nA embalagem inclui uma prateleira.","review_terms":[]}`
	if _, ok := parseAICopyTranslation(translation, source); !ok {
		t.Fatal("faithful regional translations rejected")
	}
	badTranslation := `{"es":"Un organizador de 40 cm para utensilios de cocina.\n\nEl paquete incluye una estantería.","pt":"Um organizador de 30 cm para utensílios de cozinha.\n\nA embalagem inclui uma prateleira.","review_terms":[]}`
	if _, ok := parseAICopyTranslation(badTranslation, source); ok {
		t.Fatal("translation changing a source measurement must be rejected")
	}
}
