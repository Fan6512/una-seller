package collections

import (
	"encoding/json"
	"testing"
)

func TestMissingAndNullFields(t *testing.T) {
	var a, b Input
	if err := json.Unmarshal([]byte(`{"source_platform":"amazon","source_site":"US","source_url":"https://amazon.com/dp/B123456789","collection_status":"partial"}`), &a); err != nil {
		t.Fatal(err)
	}
	if a.Price.Present {
		t.Fatal("missing price treated as present")
	}
	if err := json.Unmarshal([]byte(`{"price":null,"bullet_points":[]}`), &b); err != nil {
		t.Fatal(err)
	}
	if !b.Price.Present || !b.Price.Null || !b.BulletPoints.Present {
		t.Fatal("explicit null/empty lost")
	}
}

func TestNormalizeAndValidate(t *testing.T) {
	in := Input{Platform: "amazon", Site: "US", SourceURL: "https://www.amazon.com/gp/product/B123456789?ref_=abc", Status: "partial"}
	got, err := in.Validate()
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://www.amazon.com/dp/B123456789" {
		t.Fatalf("got %s", got)
	}
	in.SourceURL = "https://amazon.com.evil.test/dp/B123456789"
	if _, err = in.Validate(); err == nil {
		t.Fatal("accepted unsafe host")
	}
	in.SourceURL = "https://www.amazon.com/dp/B123456789"
	in.Price = Field[string]{Present: true, Value: "12.34567"}
	if _, err = in.Validate(); err == nil {
		t.Fatal("accepted imprecise money")
	}
}

func TestNormalizeDirectMeliListingAliases(t *testing.T) {
	for _, raw := range []string{
		"https://articulo.mercadolibre.com.mx/MLM-12345-first-title-_JM?tracking=1",
		"https://articulo.mercadolibre.com.mx/MLM-12345-other-title-_JM",
		"https://mercadolibre.com.mx/MLM-12345/",
		"https://www.mercadolibre.com.mx/MLM-12345-mobile",
		"https://m.mercadolibre.com.mx/%4dLM%2d12345-escaped",
		"https://www.mercadolibre.com.mx/MLM-12345-a//",
		"https://www.mercadolibre.com.mx/MLM-12345-b///",
		"https://www.mercadolibre.com.mx/MLM-12345-a%2F%2F",
		"https://m.mercadolibre.com.mx/%4dLM%2d12345-b/%2f/",
		"https://mercadolibre.com.mx/MLM-12345%2f%2F",
	} {
		got, err := normalizedURL("mercadolibre", "MLM", raw)
		if err != nil || got != "https://mercadolibre.com.mx/MLM-12345" {
			t.Fatalf("normalize %s: %s %v", raw, got, err)
		}
	}
	for _, raw := range []string{
		"https://mercadolibre.com.mx/p/MLM12345",
		"https://mercadolibre.com.mx/MLM-123456",
		"https://mercadolibre.com.mx/MLB-12345",
		"https://mercadolibre.com.mx/MLM-12345-a/extra//",
		"https://mercadolibre.com.mx/MLM-12345-a%2Fextra%2F",
		"https://mercadolibre.com.mx/MLM-12345-a/../",
		"https://mercadolibre.com.mx//MLM-12345",
	} {
		got, err := normalizedURL("mercadolibre", "MLM", raw)
		if err != nil || got == "https://mercadolibre.com.mx/MLM-12345" {
			t.Fatalf("unrelated path aliased: %s %v", got, err)
		}
	}
}
