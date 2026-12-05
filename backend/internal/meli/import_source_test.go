package meli

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestImportSourceLegacyCrossSiteIdentity(t *testing.T) {
	fixtures := map[string]string{
		"/marketplace/items/MLM11?include_attributes=all":                      `{"id":"MLM11","site_id":"MLM","seller_id":201,"user_logistic_type":"remote","cbt_item_id":"CBT1","title":"Mexico","permalink":"https://example.invalid/mx"}`,
		"/marketplace/items/MLB12?include_attributes=all":                      `{"id":"MLB12","site_id":"MLB","seller_id":202,"user_logistic_type":"remote","cbt_item_id":"CBT1","title":"Brazil"}`,
		"/marketplace/items/CBT1?include_attributes=all":                       `{"id":"CBT1","site_id":"CBT","seller_id":100,"title":"Product","variations":[{"id":10}],"marketplace_items":[{"item_id":"MLM11","site_id":"MLM"},{"item_id":"MLB12","site_id":"MLB"}]}`,
		"/marketplace/items/CBT1/migration_live_listing":                       `{"item_id":"CBT1","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`,
		"/items/CBT1/marketplace_items":                                        `{"item_id":"CBT1","marketplace_items":[{"item_id":"MLM11","site_id":"MLM"},{"item_id":"MLB12","site_id":"MLB"}]}`,
		"/marketplace/items/CBT1/description?logistic_type=remote&site_id=MLM": `{"plain_text":"Spanish"}`,
		"/marketplace/items/CBT1/description?logistic_type=remote&site_id=MLB": `{"plain_text":"","translated_plain_text":"Portuguese"}`,
	}
	get := importFixtureGetter(t, fixtures)
	a, err := readImportSource("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"}, "201", "MLM11", get)
	if err != nil {
		t.Fatal(err)
	}
	b, err := readImportSource("owner", "100", importTestMarkets(), ListingScope{"MLB", "remote"}, "202", "MLB12", get)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) || a.Key != (ImportSourceKey{"owner", "100", "legacy", "CBT1"}) ||
		len(a.Aliases) != 2 || a.Legacy == nil || len(a.Legacy.Variations) == 0 {
		t.Fatalf("cross-site legacy mismatch: %+v / %+v", a, b)
	}
	if a.Aliases[0].Description != "Portuguese" || a.Aliases[1].Description != "Spanish" ||
		a.Aliases[0].DescriptionEvidence.Plain == nil || *a.Aliases[0].DescriptionEvidence.Plain != "" ||
		a.Aliases[0].DescriptionEvidence.Translated == nil || *a.Aliases[0].DescriptionEvidence.Translated != "Portuguese" {
		t.Fatal("lost site-specific descriptions")
	}
	fixtures["/marketplace/items/CBT1?include_attributes=all"] = `{"id":"CBT1","site_id":"CBT","seller_id":999}`
	if _, err := readImportSource("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"}, "201", "MLM11", get); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("foreign parent: %v", err)
	}
}

func TestImportSourceUPFamilyCrossSiteAndVariants(t *testing.T) {
	fixtures := map[string]string{
		"/marketplace/items/MLM11?include_attributes=all":                      `{"id":"MLM11","site_id":"MLM","seller_id":201,"user_logistic_type":"remote","cbt_item_id":"CBT1","user_product_id":"MLMU11"}`,
		"/marketplace/items/MLB12?include_attributes=all":                      `{"id":"MLB12","site_id":"MLB","seller_id":202,"user_logistic_type":"remote","cbt_item_id":"CBT1","user_product_id":"MLBU12"}`,
		"/marketplace/items/MLM21?include_attributes=all":                      `{"id":"MLM21","site_id":"MLM","seller_id":201,"user_logistic_type":"remote","cbt_item_id":"CBT2","user_product_id":"MLMU21"}`,
		"/marketplace/items/CBT1?include_attributes=all":                       `{"id":"CBT1","site_id":"CBT","seller_id":100,"marketplace_items":[{"item_id":"MLM11","site_id":"MLM","logistic_type":"remote","user_id":201,"user_product_id":"MLMU11","parent_id":"CBT1","parent_user_id":100,"parent_user_product_id":"CBTU1","siteless_user_product_id":"U1"},{"item_id":"MLB12","site_id":"MLB","logistic_type":"remote","user_id":202,"user_product_id":"MLBU12","parent_id":"CBT1","parent_user_id":100,"parent_user_product_id":"CBTU1","siteless_user_product_id":"U1"}]}`,
		"/marketplace/items/CBT2?include_attributes=all":                       `{"id":"CBT2","site_id":"CBT","seller_id":100,"siteless_user_product_id":"U2"}`,
		"/user-products/MLMU11":                                                `{"id":"MLMU11","user_id":201,"family_id":601}`,
		"/user-products/MLBU12":                                                `{"id":"MLBU12","user_id":202,"family_id":602}`,
		"/user-products/MLMU21":                                                `{"id":"MLMU21","user_id":201,"family_id":601}`,
		"/user-products/U1":                                                    `{"id":"U1","user_id":100,"family_id":500,"family_name":"Product","attributes":[{"id":"SELLER_SKU","value_name":"RED"}]}`,
		"/user-products/U2":                                                    `{"id":"U2","user_id":100,"family_id":500,"family_name":"Product","attributes":[{"id":"SELLER_SKU","value_name":"BLUE"}]}`,
		"/sites/CBT/user-products-families/500":                                `{"family_id":500,"user_id":100,"user_products_ids":["U2","U1"]}`,
		"/marketplace/user-products/U1/mapping":                                `[{"item_id":"CBT1","owner_id":100,"site_id":"CBT","siteless_user_product_id":"U1","site_items":[{"item_id":"MLM11","site_id":"MLM","logistic_type":"remote"},{"item_id":"MLB12","site_id":"MLB","logistic_type":"remote"}]}]`,
		"/marketplace/user-products/U2/mapping":                                `[{"item_id":"CBT2","owner_id":100,"site_id":"CBT","siteless_user_product_id":"U2","site_items":[{"item_id":"MLM21","site_id":"MLM","logistic_type":"remote"}]}]`,
		"/marketplace/items/CBT1/description?logistic_type=remote&site_id=MLM": `{"plain_text":"Spanish"}`,
		"/marketplace/items/CBT1/description?logistic_type=remote&site_id=MLB": `{"plain_text":"Portuguese"}`,
		"/marketplace/items/CBT2/description?logistic_type=remote&site_id=MLM": `{"plain_text":"Blue"}`,
	}
	get := importFixtureGetter(t, fixtures)
	read := func(scope ListingScope, child, id string) (ImportSource, error) {
		return readImportSource("owner", "100", importTestMarkets(), scope, child, id, get)
	}
	a, err := read(ListingScope{"MLM", "remote"}, "201", "MLM11")
	if err != nil {
		t.Fatal(err)
	}
	b, err := read(ListingScope{"MLB", "remote"}, "202", "MLB12")
	if err != nil {
		t.Fatal(err)
	}
	c, err := read(ListingScope{"MLM", "remote"}, "201", "MLM21")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(a, c) || a.Key != (ImportSourceKey{"owner", "100", "up", "500"}) ||
		len(a.Variants) != 2 || a.Variants[0].UP.ID != "U1" || len(a.Variants[0].Aliases) != 2 || a.Variants[1].UP.ID != "U2" ||
		len(a.Variants[0].Parents) != 1 || a.Variants[0].Parents[0].ID != "CBT1" || !a.RequiresLegacyReconciliation {
		t.Fatalf("UP family not stable across entry points: %+v", a)
	}
	// Old CBT entry, including a closed historical listing, must resolve to
	// the same current Family and preserve the exact old-variation identities.
	fixtures["/marketplace/items/MLM90?include_attributes=all"] = `{"id":"MLM90","site_id":"MLM","seller_id":201,"user_logistic_type":"remote","cbt_item_id":"CBT90","status":"closed"}`
	fixtures["/marketplace/items/CBT90?include_attributes=all"] = `{"id":"CBT90","site_id":"CBT","seller_id":100,"status":"closed","variations":[{"id":9007199254740993},{"id":9007199254740994}]}`
	migrationPath := "/marketplace/items/CBT90/migration_live_listing"
	complete := `{"item_id":"CBT90","site_id":"CBT","parent_id":999,"migration_completed":"2026-04-20T20:16:14Z","activation_completed":"2026-04-20T20:16:14Z","new_items":[{"variation_id":9007199254740993,"new_item_id":"CBT1","new_user_product_id":"U1","migration_status":"completed","migration_completed":"2026-04-20T20:16:14Z"},{"variation_id":9007199254740994,"new_item_id":"CBT2","new_user_product_id":"U2","migration_status":"completed","migration_completed":"2026-04-20T20:16:14Z"}]}`
	fixtures[migrationPath] = complete
	historical, err := read(ListingScope{"MLM", "remote"}, "201", "MLM90")
	if err != nil || historical.Key != a.Key || historical.Migration == nil ||
		historical.Migration.LegacyParent != "CBT90" || len(historical.Migration.Variants) != 2 ||
		historical.Migration.Variants[0].Variation.String() != "9007199254740993" || !reflect.DeepEqual(historical.Variants, a.Variants) {
		t.Fatalf("historical entry did not resolve to canonical UP: %+v, %v", historical, err)
	}
	for _, bad := range []string{
		strings.Replace(complete, `"activation_completed":"2026-04-20T20:16:14Z"`, `"activation_completed":null`, 1),
		strings.Replace(complete, `"migration_status":"completed"`, `"migration_status":"pending"`, 1),
		strings.Replace(complete, `9007199254740994`, `9007199254740993`, 1),
		strings.Replace(complete, `"new_user_product_id":"U2"`, `"new_user_product_id":"U999"`, 1),
		strings.Replace(complete, `"new_item_id":"CBT2"`, `"new_item_id":"CBT999"`, 1),
	} {
		fixtures[migrationPath] = bad
		if got, err := read(ListingScope{"MLM", "remote"}, "201", "MLM90"); !errors.Is(err, ErrImportMigrationPending) || got.Key.ID != "" {
			t.Fatalf("uncertain migration generated a candidate: %+v, %v", got, err)
		}
	}
	fixtures[migrationPath] = complete

	// A contradictory local UP in the official parent mapping must not be accepted.
	original := fixtures["/marketplace/items/CBT1?include_attributes=all"]
	fixtures["/marketplace/items/CBT1?include_attributes=all"] = strings.Replace(original, `"user_product_id":"MLMU11"`, `"user_product_id":"MLMU999"`, 1)
	if _, err := read(ListingScope{"MLM", "remote"}, "201", "MLM11"); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("contradictory parent UP mapping accepted: %v", err)
	}
	fixtures["/marketplace/items/CBT1?include_attributes=all"] = original

	fixtures["/sites/CBT/user-products-families/500"] = `{"family_id":500,"user_id":100,"user_products_ids":["U1","U1"]}`
	if _, err := read(ListingScope{"MLM", "remote"}, "201", "MLM11"); !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("duplicate family member accepted: %v", err)
	}
	fixtures["/sites/CBT/user-products-families/500"] = `{"family_id":500,"user_id":100,"user_products_ids":["U1","U2"]}`
	fixtures["/marketplace/user-products/U2/mapping"] = `[{"item_id":"CBT2","owner_id":999,"site_id":"CBT","siteless_user_product_id":"U2","site_items":[]}]`
	if _, err := read(ListingScope{"MLM", "remote"}, "201", "MLM11"); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("foreign mapping accepted: %v", err)
	}
}

func TestImportSourceUnresolvedUPDoesNotFallBackToLegacy(t *testing.T) {
	get := importFixtureGetter(t, map[string]string{
		"/marketplace/items/MLM11?include_attributes=all": `{"id":"MLM11","site_id":"MLM","seller_id":201,"user_logistic_type":"remote","cbt_item_id":"CBT1","user_product_id":"MLMU11"}`,
		"/marketplace/items/CBT1?include_attributes=all":  `{"id":"CBT1","site_id":"CBT","seller_id":100}`,
	})
	if _, err := readImportSource("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"}, "201", "MLM11", get); !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("unresolved UP accepted: %v", err)
	}
}

func importTestMarkets() []Marketplace {
	return []Marketplace{
		{UserID: "201", SiteID: "MLM", LogisticType: "remote"},
		{UserID: "202", SiteID: "MLB", LogisticType: "remote"},
	}
}

func importFixtureGetter(t *testing.T, fixtures map[string]string) importGetter {
	t.Helper()
	return func(path string, target any) error {
		raw, ok := fixtures[path]
		if !ok {
			t.Fatalf("unexpected read %s", path)
		}
		return json.Unmarshal([]byte(raw), target)
	}
}

func TestReadImportMigrationRequiresExplicitNotStartedEvidence(t *testing.T) {
	parent := ImportSourceItem{ID: "CBT123", Site: "CBT"}
	get := func(raw string) importGetter {
		return func(_ string, target any) error {
			return json.Unmarshal([]byte(raw), target)
		}
	}
	notStarted := `{"item_id":"CBT123","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`
	migration, err := readImportMigration(parent, get(notStarted))
	if err != nil || migration != nil {
		t.Fatalf("documented not-started state: migration=%+v err=%v", migration, err)
	}
	missingItems := `{"item_id":"CBT123","site_id":"CBT","migration_completed":null,"activation_completed":null}`
	if _, err := readImportMigration(parent, get(missingItems)); !errors.Is(err, ErrImportMigrationPending) {
		t.Fatalf("missing new_items must fail closed: %v", err)
	}
}

func TestReadImportMigrationDoesNotTreatHTTPErrorsAsNotStarted(t *testing.T) {
	parent := ImportSourceItem{ID: "CBT123", Site: "CBT"}
	for _, status := range []int{http.StatusBadRequest, http.StatusNotFound} {
		get := func(_ string, _ any) error { return ListingPlatformError(status) }
		if migration, err := readImportMigration(parent, get); err == nil || migration != nil {
			t.Fatalf("HTTP %d must not become a Legacy/no-migration result: migration=%+v err=%v", status, migration, err)
		}
	}
}

func TestExpectedCBTParentUPIDUsesDocumentedFormat(t *testing.T) {
	if got := expectedCBTParentUPID("U3687816070"); got != "CBTU3687816070" {
		t.Fatalf("CBT parent UP ID=%q", got)
	}
}
