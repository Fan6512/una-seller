package meli

import (
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

func packageTestRule(id, valueType, defaultUnit string, units ...string) publicationAttributeRule {
	rule := publicationAttributeRule{
		ID: id, Type: valueType, DefaultUnit: defaultUnit, Tags: map[string]bool{},
	}
	for _, unit := range units {
		rule.Units = append(rule.Units, struct {
			ID string `json:"id"`
		}{ID: unit})
	}
	return rule
}

func TestBuildPackagePublicationAttributesUsesOfficialUnits(t *testing.T) {
	fields := collections.ListingFields{}
	fields.CategoryID = "CBT416197"
	fields.WeightG = "250"
	fields.LengthCM = "12.5"
	fields.WidthCM = "3"
	fields.HeightCM = "4"

	rules := make(map[string]publicationAttributeRule, 4)
	rules["PACKAGE_WEIGHT"] = packageTestRule("PACKAGE_WEIGHT", "number_unit", "kg", "g", "kg")
	rules["PACKAGE_WEIGHT"].Tags["hidden"] = true
	rules["PACKAGE_LENGTH"] = packageTestRule("PACKAGE_LENGTH", "number_unit", "mm", "cm", "mm")
	rules["PACKAGE_WIDTH"] = packageTestRule("PACKAGE_WIDTH", "number", "", "")
	rules["PACKAGE_HEIGHT"] = packageTestRule("PACKAGE_HEIGHT", "number_unit", "m", "cm", "m")
	attributes, err := buildPackagePublicationAttributes(fields, rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(attributes) != 4 {
		t.Fatalf("got %d package attributes, want 4", len(attributes))
	}
	want := make(map[string]string, 4)
	want["PACKAGE_WEIGHT"] = "0.25 kg"
	want["PACKAGE_LENGTH"] = "125 mm"
	want["PACKAGE_WIDTH"] = "3"
	want["PACKAGE_HEIGHT"] = "0.04 m"
	for _, attribute := range attributes {
		if len(attribute.Values) != 1 {
			t.Fatalf("%s has %d values, want 1", attribute.ID, len(attribute.Values))
		}
		if got := attribute.Values[0].Name; got != want[attribute.ID] {
			t.Errorf("%s = %q, want %q", attribute.ID, got, want[attribute.ID])
		}
	}
}

func TestBuildPackagePublicationAttributesLeavesBlankFieldsAbsent(t *testing.T) {
	fields := collections.ListingFields{}
	fields.CategoryID = "CBT1"
	fields.WeightG = "250"
	rules := make(map[string]publicationAttributeRule, 1)
	rules["PACKAGE_WEIGHT"] = packageTestRule("PACKAGE_WEIGHT", "number_unit", "g", "g")
	attributes, err := buildPackagePublicationAttributes(fields, rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(attributes) != 1 || attributes[0].ID != "PACKAGE_WEIGHT" {
		t.Fatalf("unexpected package attributes: %+v", attributes)
	}
}

func TestBuildPackagePublicationAttributesRejectsMissingOrUnsupportedOfficialRules(t *testing.T) {
	fields := collections.ListingFields{CategoryID: "CBT1", WeightG: "250"}
	if _, err := buildPackagePublicationAttributes(fields, map[string]publicationAttributeRule{}); err == nil {
		t.Fatal("missing official PACKAGE_WEIGHT rule was accepted")
	}

	rules := make(map[string]publicationAttributeRule, 1)
	rules["PACKAGE_WEIGHT"] = packageTestRule("PACKAGE_WEIGHT", "number_unit", "lb", "lb")
	if _, err := buildPackagePublicationAttributes(fields, rules); err == nil {
		t.Fatal("unsupported non-metric unit was accepted")
	}

	rules["PACKAGE_WEIGHT"] = packageTestRule("PACKAGE_WEIGHT", "string", "", "")
	if _, err := buildPackagePublicationAttributes(fields, rules); err == nil {
		t.Fatal("non-numeric official package rule was accepted")
	}

	childRule := packageTestRule("PACKAGE_WEIGHT", "number_unit", "g", "g")
	childRule.Hierarchy = "CHILD_PK"
	rules["PACKAGE_WEIGHT"] = childRule
	if _, err := buildPackagePublicationAttributes(fields, rules); err == nil {
		t.Fatal("SKU-dependent package measurement was accepted")
	}

	rules["PACKAGE_WEIGHT"] = packageTestRule("PACKAGE_WEIGHT", "number_unit", "g", "g")
	rules["PACKAGE_WEIGHT"].Tags["read_only"] = true
	if _, err := buildPackagePublicationAttributes(fields, rules); err == nil {
		t.Fatal("read-only official package measurement was accepted")
	}
}

func TestBuildPackagePublicationAttributesRejectsNonPositiveOrMalformedMeasurements(t *testing.T) {
	rules := make(map[string]publicationAttributeRule, 1)
	rules["PACKAGE_WEIGHT"] = packageTestRule("PACKAGE_WEIGHT", "number_unit", "g", "g")
	for _, value := range []string{"0", "-1", "1e3", "abc"} {
		fields := collections.ListingFields{}
		fields.CategoryID = "CBT1"
		fields.WeightG = value
		if _, err := buildPackagePublicationAttributes(fields, rules); err == nil {
			t.Errorf("invalid package weight %q was accepted", value)
		}
	}
}

func TestIsPackagePublicationAttribute(t *testing.T) {
	for _, id := range []string{"PACKAGE_WEIGHT", "PACKAGE_LENGTH", "PACKAGE_WIDTH", "PACKAGE_HEIGHT"} {
		if !isPackagePublicationAttribute(id) {
			t.Errorf("%s was not recognized as a managed package attribute", id)
		}
	}
	if isPackagePublicationAttribute("WEIGHT") {
		t.Fatal("product weight must not be treated as package weight")
	}
}
