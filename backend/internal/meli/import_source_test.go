package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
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
	// Compare selected-source identity with the complete reader without
	// reading any descriptions or sibling aliases.
	for _, tc := range []struct {
		scope ListingScope
		child string
		item  string
	}{
		{ListingScope{"MLM", "remote"}, "201", "MLM11"},
		{ListingScope{"MLB", "remote"}, "202", "MLB12"},
	} {
		calls := 0
		light := func(path string, target any) error {
			calls++
			if strings.Contains(path, "/description?") {
				t.Fatal("identity probe fetched description")
			}
			return get(path, target)
		}
		got, err := readImportIdentityCandidate("owner", "100", importTestMarkets(), tc.scope, tc.child, tc.item, light)
		if err != nil || got.Key != a.Key || !reflect.DeepEqual(got.Variations, []string{"10"}) || calls != 4 {
			t.Fatalf("Legacy identity probe: %+v err=%v calls=%d", got, err, calls)
		}
	}
	// Both directions must agree when the parent explicitly lists aliases.
	parentPath, mappingPath := "/marketplace/items/CBT1?include_attributes=all", "/items/CBT1/marketplace_items"
	for _, path := range []string{parentPath, mappingPath} {
		original := fixtures[path]
		fixtures[path] = strings.Replace(original, `,{"item_id":"MLB12","site_id":"MLB"}`, "", 1)
		got, err := readImportSource("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"}, "201", "MLM11", get)
		if !errors.Is(err, ErrImportSourceIncomplete) || !reflect.DeepEqual(got, ImportSource{}) {
			t.Fatalf("missing Legacy alias in %s yielded a candidate: %+v, %v", path, got, err)
		}
		fixtures[path] = original
	}
	fixtures["/marketplace/items/CBT1?include_attributes=all"] = `{"id":"CBT1","site_id":"CBT","seller_id":999}`
	if _, err := readImportSource("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"}, "201", "MLM11", get); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("foreign parent: %v", err)
	}
}

func TestWB06D35CImportSourceRetainsCumulativeAliasLimit(t *testing.T) {
	buildFixtures := func(u1Aliases, u2Aliases int) map[string]string {
		fixtures := map[string]string{
			"/user-products/U1":                                                    `{"id":"U1","user_id":100,"family_id":500}`,
			"/user-products/U2":                                                    `{"id":"U2","user_id":100,"family_id":500}`,
			"/sites/CBT/user-products-families/500":                                `{"family_id":500,"user_id":100,"user_products_ids":["U1","U2"]}`,
			"/marketplace/items/CBT1?include_attributes=all":                       `{"id":"CBT1","site_id":"CBT","seller_id":100,"siteless_user_product_id":"U1"}`,
			"/marketplace/items/CBT2?include_attributes=all":                       `{"id":"CBT2","site_id":"CBT","seller_id":100,"siteless_user_product_id":"U2"}`,
			"/marketplace/items/CBT1/description?logistic_type=remote&site_id=MLM": `{"plain_text":"test"}`,
			"/marketplace/items/CBT2/description?logistic_type=remote&site_id=MLM": `{"plain_text":"test"}`,
			"/user-products/MLMU1":                                                 `{"id":"MLMU1","user_id":201,"family_id":601}`,
			"/user-products/MLMU2":                                                 `{"id":"MLMU2","user_id":201,"family_id":602}`,
		}
		for _, member := range []struct {
			id    string
			root  string
			up    string
			count int
			start int
		}{{"U1", "CBT1", "MLMU1", u1Aliases, 1}, {"U2", "CBT2", "MLMU2", u2Aliases, 10001}} {
			links := make([]string, 0, member.count)
			for i := 0; i < member.count; i++ {
				item := fmt.Sprintf("MLM%d", member.start+i)
				fixtures["/marketplace/items/"+item+"?include_attributes=all"] = fmt.Sprintf(
					`{"id":%q,"site_id":"MLM","seller_id":201,"user_logistic_type":"remote","cbt_item_id":%q,"user_product_id":%q,"siteless_user_product_id":%q}`,
					item, member.root, member.up, member.id)
				links = append(links, fmt.Sprintf(
					`{"item_id":%q,"site_id":"MLM","logistic_type":"remote","user_id":201,"user_product_id":%q,"parent_id":%q,"parent_user_id":100,"parent_user_product_id":%q,"siteless_user_product_id":%q}`,
					item, member.up, member.root, "CBT"+member.id, member.id))
			}
			mapping := fmt.Sprintf(
				`[{"item_id":%q,"owner_id":100,"site_id":"CBT","siteless_user_product_id":%q,"site_items":[%s]}]`,
				member.root, member.id, strings.Join(links, ","))
			fixtures["/marketplace/user-products/"+member.id+"/mapping"] = mapping
		}
		return fixtures
	}

	// A complete single-source read allows the exact historical limit.
	fixtures := buildFixtures(250, 250)
	got, err := readImportSourceMode("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"},
		"201", "MLM1", importFixtureGetter(t, fixtures), true)
	if err != nil {
		t.Fatalf("500 Family aliases across two UPs were rejected: %v", err)
	}
	aliases := 0
	for _, variant := range got.Variants {
		aliases += len(variant.Aliases)
	}
	if len(got.Variants) != 2 || aliases != 500 {
		t.Fatalf("Family alias coverage mismatch: variants=%d aliases=%d", len(got.Variants), aliases)
	}

	// A Family split across two UPs cannot bypass the single-source cap.
	fixtures = buildFixtures(250, 251)
	_, err = readImportSourceMode("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"},
		"201", "MLM1", importFixtureGetter(t, fixtures), true)
	if !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("501 aliases across two UPs were accepted in a single-source read: %v", err)
	}

	// This is the same complete reader that receives frozen mappings from
	// the batch child. It keeps its own per-UP limit rather than borrowing
	// the ordinary reader's cumulative limit.
	batch, err := readBatchImportSource("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"},
		"201", "MLM1", importFixtureGetter(t, fixtures))
	if err != nil || len(batch.Variants) != 2 || len(batch.Variants[0].Aliases) != 250 || len(batch.Variants[1].Aliases) != 251 {
		t.Fatalf("batch Family could not read 501 aliases across two UPs: variants=%d error=%v", len(batch.Variants), err)
	}
	_, err = readBatchImportSource("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"},
		"201", "MLM1", importFixtureGetter(t, buildFixtures(1, 501)))
	if !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("batch accepted 501 aliases on one UP: %v", err)
	}
}

func TestWB06D35CImportSourceUPFamilyCrossSiteAndVariants(t *testing.T) {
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
		"/marketplace/user-products/U1/mapping":                                `[{"item_id":"CBT1","owner_id":100,"site_id":"CBT","siteless_user_product_id":"U1","site_items":[{"item_id":"MLM11","site_id":"MLM","logistic_type":"remote","user_id":201,"seller_id":201,"user_product_id":"MLMU11","parent_id":"CBT1","parent_user_id":100,"parent_user_product_id":"CBTU1","siteless_user_product_id":"U1"},{"item_id":"MLB12","site_id":"MLB","logistic_type":"remote","user_id":202,"seller_id":202,"user_product_id":"MLBU12","parent_id":"CBT1","parent_user_id":100,"parent_user_product_id":"CBTU1","siteless_user_product_id":"U1"}]}]`,
		"/marketplace/user-products/U2/mapping":                                `[{"item_id":"CBT2","owner_id":100,"site_id":"CBT","siteless_user_product_id":"U2","site_items":[{"item_id":"MLM21","site_id":"MLM","logistic_type":"remote","user_id":201,"seller_id":201,"user_product_id":"MLMU21","parent_id":"CBT2","parent_user_id":100,"parent_user_product_id":"CBTU2","siteless_user_product_id":"U2"}]}]`,
		"/marketplace/items/CBT1/description?logistic_type=remote&site_id=MLM": `{"plain_text":"Spanish"}`,
		"/marketplace/items/CBT1/description?logistic_type=remote&site_id=MLB": `{"plain_text":"Portuguese"}`,
		"/marketplace/items/CBT2/description?logistic_type=remote&site_id=MLM": `{"plain_text":"Blue"}`,
	}
	candidateGet := importFixtureGetter(t, fixtures)
	mappingCalls := map[string]int{}
	countingGet := func(path string, target any) error {
		if strings.HasSuffix(path, "/mapping") {
			mappingCalls[path]++
		}
		return candidateGet(path, target)
	}
	const proofOwner = "11111111-1111-4111-8111-111111111111"
	candidate, candidateErr := readImportIdentityCandidateWithFamilyProof(
		proofOwner, "100", importTestMarkets(), ListingScope{"MLM", "remote"}, "201", "MLM11", countingGet, &copyBatchFamilyProgress{})
	if candidateErr != nil || candidate.FamilyProof == nil ||
		!reflect.DeepEqual(candidate.Members, []string{"U1", "U2"}) {
		t.Fatalf("selected-UP identity reader did not produce complete Family proof: %+v %v", candidate, candidateErr)
	}
	if mappingCalls["/marketplace/user-products/U1/mapping"] != 1 ||
		mappingCalls["/marketplace/user-products/U2/mapping"] != 1 {
		t.Fatalf("selected mapping preload/sibling mapping reads=%v", mappingCalls)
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
	// Family proof conversion consumes the exact validated mapping links retained
	// by the complete reader; it must not depend on optional CBT parent metadata.
	proofSource := a
	proofSource.Key.Owner = proofOwner
	proofSource.Variants = append([]ImportSourceVariant(nil), a.Variants...)
	for i := range proofSource.Variants {
		proofSource.Variants[i].Parents = append([]ImportSourceItem(nil), a.Variants[i].Parents...)
		proofSource.Variants[i].Aliases = append([]ImportSourceAlias(nil), a.Variants[i].Aliases...)
		for j := range proofSource.Variants[i].Parents {
			proofSource.Variants[i].Parents[j].Markets = nil
		}
	}
	familyProof, err := copyBatchFamilyProofFromImportSource(proofOwner, "100", proofSource, time.Now())
	if err != nil || validateCopyBatchFamilyProof(familyProof) != nil ||
		!reflect.DeepEqual(familyProof.MemberIDs, []string{"U1", "U2"}) {
		t.Fatalf("complete ImportSource did not produce a valid Family proof: %+v %v", familyProof, err)
	}
	var preservedOptional bool
	for _, mapping := range familyProof.Mappings {
		if mapping.UPID != "U1" {
			continue
		}
		for _, alias := range mapping.Aliases {
			if alias.ItemID == "MLM11" && alias.UserID != nil && *alias.UserID == "201" &&
				alias.ParentUserProductID != nil && *alias.ParentUserProductID == "CBTU1" {
				preservedOptional = true
			}
		}
	}
	if !preservedOptional {
		t.Fatal("Family proof conversion dropped exact optional mapping-link identity fields")
	}
	badSource := proofSource
	badSource.Variants = append([]ImportSourceVariant(nil), proofSource.Variants...)
	badSource.Variants[0].Aliases = append([]ImportSourceAlias(nil), proofSource.Variants[0].Aliases...)
	badSource.Variants[0].Aliases[0].identityLink.ParentUP = "CBTU999"
	if _, err := copyBatchFamilyProofFromImportSource(proofOwner, "100", badSource, time.Now()); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("mismatched source mapping identity was accepted: %v", err)
	}
	badParent := proofSource
	badParent.Variants = append([]ImportSourceVariant(nil), proofSource.Variants...)
	badParent.Variants[0].Parents = append([]ImportSourceItem(nil), proofSource.Variants[0].Parents...)
	badParent.Variants[0].Parents[0].Seller = json.Number("999")
	if _, err := copyBatchFamilyProofFromImportSource(proofOwner, "100", badParent, time.Now()); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("foreign CBT parent seller was accepted: %v", err)
	}

	if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(a, c) || a.Key != (ImportSourceKey{"owner", "100", "up", "500"}) ||
		len(a.Variants) != 2 || a.Variants[0].UP.ID != "U1" || len(a.Variants[0].Aliases) != 2 || a.Variants[1].UP.ID != "U2" ||
		len(a.Variants[0].Parents) != 1 || a.Variants[0].Parents[0].ID != "CBT1" || !a.RequiresLegacyReconciliation {
		t.Fatalf("UP family not stable across entry points: %+v", a)
	}
	for _, tc := range []struct {
		scope ListingScope
		child string
		item  string
	}{
		{ListingScope{"MLM", "remote"}, "201", "MLM11"},
		{ListingScope{"MLB", "remote"}, "202", "MLB12"},
		{ListingScope{"MLM", "remote"}, "201", "MLM21"},
	} {
		calls := 0
		light := func(path string, target any) error {
			calls++
			if strings.Contains(path, "/description?") {
				t.Fatal("identity probe fetched description")
			}
			return get(path, target)
		}
		got, err := readImportIdentityCandidate("owner", "100", importTestMarkets(), tc.scope, tc.child, tc.item, light)
		if err != nil || got.Key != a.Key || !reflect.DeepEqual(got.Members, []string{"U1", "U2"}) || calls != 6 {
			t.Fatalf("UP identity probe: %+v err=%v calls=%d", got, err, calls)
		}
	}

	// Check both directions using the same selected Mexico entry. Brazil
	// must not silently disappear even when the selected entry still exists.
	parentPath, mappingPath := "/marketplace/items/CBT1?include_attributes=all", "/marketplace/user-products/U1/mapping"
	for _, tc := range []struct {
		path string
		link string
	}{
		{parentPath, `,{"item_id":"MLB12","site_id":"MLB","logistic_type":"remote","user_id":202,"user_product_id":"MLBU12","parent_id":"CBT1","parent_user_id":100,"parent_user_product_id":"CBTU1","siteless_user_product_id":"U1"}`},
		{mappingPath, `,{"item_id":"MLB12","site_id":"MLB","logistic_type":"remote","user_id":202,"seller_id":202,"user_product_id":"MLBU12","parent_id":"CBT1","parent_user_id":100,"parent_user_product_id":"CBTU1","siteless_user_product_id":"U1"}`},
	} {
		original := fixtures[tc.path]
		fixtures[tc.path] = strings.Replace(original, tc.link, "", 1)
		if fixtures[tc.path] == original {
			t.Fatalf("fixture link not found: %s", tc.path)
		}
		got, err := read(ListingScope{"MLM", "remote"}, "201", "MLM11")
		if !errors.Is(err, ErrImportSourceIncomplete) || !reflect.DeepEqual(got, ImportSource{}) {
			t.Fatalf("missing UP alias in %s yielded a candidate: %+v, %v", tc.path, got, err)
		}
		fixtures[tc.path] = original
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
	migratedCandidate, err := readImportIdentityCandidate("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"}, "201", "MLM90", get)
	if err != nil || migratedCandidate.Key != a.Key || migratedCandidate.MigratedFrom != "CBT90" ||
		!reflect.DeepEqual(migratedCandidate.Members, []string{"U1", "U2"}) {
		t.Fatalf("historical identity probe did not converge: %+v %v", migratedCandidate, err)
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
		got, err := readImportIdentityCandidate("owner", "100", importTestMarkets(), ListingScope{"MLM", "remote"}, "201", "MLM90", get)
		if !errors.Is(err, ErrImportMigrationPending) || got.Key.ID != "" {
			t.Fatalf("identity probe accepted uncertain migration: %+v %v", got, err)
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

func TestImportAliasCoverageExplicitAndAbsentEvidence(t *testing.T) {
	mx := importLink{Item: "MLM11", Site: "MLM", Logistic: "remote"}
	br := importLink{Item: "MLB12", Site: "MLB", Logistic: "remote"}
	other := importLink{Item: "MLA33", Site: "MLA", Logistic: "remote"}
	for _, tc := range []struct {
		name    string
		parent  []importLink
		mapping []importLink
		want    error
	}{
		{"absent parent array", nil, []importLink{mx}, nil},
		{"explicit empty parent array", []importLink{}, []importLink{mx}, ErrImportSourceIncomplete},
		{"same aliases in different order", []importLink{br, mx}, []importLink{mx, br}, nil},
		{"out of scope parent alias", []importLink{mx, other}, []importLink{mx}, nil},
		{"omitted logistics still relevant", []importLink{mx, {Item: "MLB12", Site: "MLB"}}, []importLink{mx}, ErrImportSourceIncomplete},
		{"duplicate parent alias", []importLink{mx, mx}, []importLink{mx}, ErrImportSourceIncomplete},
		{"duplicate mapping alias", []importLink{mx}, []importLink{mx, mx}, ErrImportSourceIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifyImportAliasCoverage(tc.parent, tc.mapping, importTestMarkets()); !errors.Is(err, tc.want) {
				t.Fatalf("alias coverage error=%v, want %v", err, tc.want)
			}
		})
	}
}

func TestWB06D35CAliasAuthorizationRequiresCurrentMarkets(t *testing.T) {
	markets := []Marketplace{{UserID: "201", SiteID: "MLM", LogisticType: "remote"}}
	mx := importLink{Item: "MLM11", Site: "MLM", Logistic: "remote", Seller: "201", SellerID: "201"}
	br := importLink{Item: "MLB12", Site: "MLB", Logistic: "remote", Seller: "202", SellerID: "202"}
	for _, tc := range []struct {
		name            string
		parent, mapping []importLink
		want            error
	}{
		{"authorized mapping without parent evidence", nil, []importLink{mx}, nil},
		{"mapping alias outside authorized markets", nil, []importLink{br}, ErrListingIdentity},
		{"unavailable parent alias is not required", []importLink{mx, br}, []importLink{mx}, nil},
		{"unavailable parent alias cannot be reintroduced", []importLink{mx, br}, []importLink{mx, br}, ErrImportSourceIncomplete},
		{"foreign seller in authorized site", nil, []importLink{{Item: "MLM11", Site: "MLM", Logistic: "remote", Seller: "999"}}, ErrListingIdentity},
		{"unapproved logistics in authorized site", nil, []importLink{{Item: "MLM11", Site: "MLM", Logistic: "flex"}}, ErrListingIdentity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifyImportAliasCoverage(tc.parent, tc.mapping, markets); !errors.Is(err, tc.want) {
				t.Fatalf("alias coverage error=%v, want %v", err, tc.want)
			}
		})
	}
	// Both entry points use the same Legacy source reader. An absent parent
	// alias array must not let a mapping add an unauthorized site alias.
	fixtures := map[string]string{
		"/marketplace/items/MLM11?include_attributes=all": `{"id":"MLM11","site_id":"MLM","seller_id":201,"user_logistic_type":"remote","cbt_item_id":"CBT1","title":"Mexico"}`,
		"/marketplace/items/CBT1?include_attributes=all":  `{"id":"CBT1","site_id":"CBT","seller_id":100,"title":"Product","variations":[{"id":10}]}`,
		"/marketplace/items/CBT1/migration_live_listing":  `{"item_id":"CBT1","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`,
		"/items/CBT1/marketplace_items":                   `{"item_id":"CBT1","marketplace_items":[{"item_id":"MLM11","site_id":"MLM","logistic_type":"remote","user_id":201,"seller_id":201},{"item_id":"MLB12","site_id":"MLB","logistic_type":"remote","user_id":202,"seller_id":202}]}`,
	}
	get := importFixtureGetter(t, fixtures)
	readers := []struct {
		name string
		read func(string, string, []Marketplace, ListingScope, string, string, importGetter) (ImportSource, error)
	}{
		{"single", readImportSource},
		{"batch", readBatchImportSource},
	}
	for _, reader := range readers {
		t.Run(reader.name+" reader rejects unapproved mapping alias", func(t *testing.T) {
			got, err := reader.read("owner", "100", markets, ListingScope{"MLM", "remote"}, "201", "MLM11", get)
			if !errors.Is(err, ErrListingIdentity) || !reflect.DeepEqual(got, ImportSource{}) {
				t.Fatalf("unapproved Legacy mapping alias returned source=%+v err=%v, want empty source and ErrListingIdentity", got, err)
			}
		})
	}
}

func TestWB06D35FFairSchedulerWeightsUseObservedLatency(t *testing.T) {
	gate := importSourceRequestGate{interval: time.Nanosecond}
	samples := []struct {
		lane    importSourceLane
		latency time.Duration
	}{
		{importSourceLaneSingle, 40 * time.Millisecond},
		{importSourceLaneCoordinator, 20 * time.Millisecond},
		{importSourceLaneChild, 30 * time.Millisecond},
	}
	for _, sample := range samples {
		if err := gate.acquireLane(context.Background(), sample.lane); err != nil {
			t.Fatal(err)
		}
		gate.releaseMeasured(http.StatusOK, "", sample.latency)
	}
	weights := gate.weightSnapshot()
	if weights[importSourceLaneSingle] != 80*time.Millisecond ||
		weights[importSourceLaneCoordinator] != 20*time.Millisecond ||
		weights[importSourceLaneChild] != 30*time.Millisecond {
		t.Fatalf("weights were not derived from measured lane latency: %v", weights)
	}
	if weights[importSourceLaneSingle] <= weights[importSourceLaneCoordinator] ||
		weights[importSourceLaneSingle] <= weights[importSourceLaneChild] {
		t.Fatalf("single lane is not the highest-weight lane: %v", weights)
	}
}

func runWB06D35FGateLoad(t *testing.T, lanes []importSourceLane, requests int, latency [importSourceLaneCount]time.Duration) map[importSourceLane][]time.Duration {
	t.Helper()
	gate := importSourceRequestGate{interval: importSourceRequestInterval}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var workers sync.WaitGroup
	var mu sync.Mutex
	waits := make(map[importSourceLane][]time.Duration, importSourceLaneCount)
	errs := make(chan error, len(lanes))
	for _, lane := range lanes {
		lane := lane
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := 0; i < requests; i++ {
				queuedAt := time.Now()
				if err := gate.acquireLane(ctx, lane); err != nil {
					errs <- err
					return
				}
				wait := time.Since(queuedAt)
				mu.Lock()
				waits[lane] = append(waits[lane], wait)
				mu.Unlock()
				time.Sleep(latency[lane])
				gate.releaseMeasured(http.StatusOK, "", latency[lane])
			}
		}()
	}
	workers.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	return waits
}

func wb06D35FP95(values []time.Duration) time.Duration {
	ordered := append([]time.Duration(nil), values...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	if len(ordered) == 0 {
		return 0
	}
	index := (95*len(ordered)+99)/100 - 1
	return ordered[index]
}

func TestWB06D35FFairSchedulerSingleP95WithinTwoPacingSlots(t *testing.T) {
	latency := [importSourceLaneCount]time.Duration{
		20 * time.Millisecond,
		15 * time.Millisecond,
		30 * time.Millisecond,
	}
	baseline := runWB06D35FGateLoad(t, []importSourceLane{importSourceLaneSingle}, 100, latency)
	mixed := runWB06D35FGateLoad(t, []importSourceLane{
		importSourceLaneSingle, importSourceLaneCoordinator, importSourceLaneChild,
	}, 100, latency)
	baseP95 := wb06D35FP95(baseline[importSourceLaneSingle])
	mixedP95 := wb06D35FP95(mixed[importSourceLaneSingle])
	if len(mixed[importSourceLaneCoordinator]) != 100 || len(mixed[importSourceLaneChild]) != 100 {
		t.Fatalf("a batch lane starved under continuous mixed load: coordinator=%d child=%d",
			len(mixed[importSourceLaneCoordinator]), len(mixed[importSourceLaneChild]))
	}
	// The deterministic admission-order test below enforces the exact two-slot
	// bound. This wall-clock sample also includes timer/runtime jitter, so allow
	// 10 ms beyond the two 100 ms pacing slots rather than hiding regressions
	// behind the former one-second threshold.
	const measurementTolerance = 10 * time.Millisecond
	maximumRegression := 2*importSourceRequestInterval + measurementTolerance
	if mixedP95 > baseP95+maximumRegression {
		t.Fatalf("single request-gate P95 exceeded two pacing slots: baseline=%s mixed=%s delta=%s maximum_delta=%s",
			baseP95, mixedP95, mixedP95-baseP95, maximumRegression)
	}
	t.Logf("single gate-wait P95 n=%d baseline=%s mixed n=%d mixed=%s delta=%s max_delta=%s; coordinator and child each completed 100 requests",
		len(baseline[importSourceLaneSingle]), baseP95, len(mixed[importSourceLaneSingle]), mixedP95, mixedP95-baseP95, maximumRegression)
}

func TestWB06D35FSingleWaitBoundedByTwoPacingSlots(t *testing.T) {
	for _, tc := range []struct {
		name    string
		latency [importSourceLaneCount]time.Duration
	}{
		{"equal", [importSourceLaneCount]time.Duration{100 * time.Millisecond, 100 * time.Millisecond, 100 * time.Millisecond}},
		{"slow coordinator", [importSourceLaneCount]time.Duration{time.Millisecond, 30 * time.Second, 5 * time.Millisecond}},
		{"slow single", [importSourceLaneCount]time.Duration{30 * time.Second, time.Millisecond, 5 * time.Millisecond}},
		{"slow child", [importSourceLaneCount]time.Duration{time.Millisecond, 5 * time.Millisecond, 30 * time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			gate := importSourceRequestGate{interval: time.Nanosecond, latencyEWMA: tc.latency}
			newWaiter := func(lane importSourceLane) *importSourceGateWaiter {
				return &importSourceGateWaiter{ctx: ctx, lane: lane, ready: make(chan struct{})}
			}
			gate.mu.Lock()
			for lane := importSourceLane(0); lane < importSourceLaneCount; lane++ {
				for i := 0; i < 4; i++ {
					gate.queues[lane] = append(gate.queues[lane], newWaiter(lane))
				}
			}
			gate.dispatchLocked()
			gate.mu.Unlock()

			var counts, gaps [importSourceLaneCount]int
			for slot := 0; slot < 120; slot++ {
				gate.mu.Lock()
				w := gate.active
				if w == nil {
					gate.mu.Unlock()
					t.Fatalf("no active waiter at slot %d", slot)
				}
				gate.queues[w.lane] = append(gate.queues[w.lane], newWaiter(w.lane))
				gate.mu.Unlock()
				select {
				case <-w.ready:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}

				counts[w.lane]++
				for lane := importSourceLane(0); lane < importSourceLaneCount; lane++ {
					if lane == w.lane {
						gaps[lane] = 0
						continue
					}
					gaps[lane]++
					limit := 3
					if lane == importSourceLaneSingle {
						limit = 2
					}
					if gaps[lane] > limit {
						t.Fatalf("lane %d waited behind %d grants; counts=%v", lane, gaps[lane], counts)
					}
				}
				gate.releaseMeasured(http.StatusOK, "", tc.latency[w.lane])
			}
			if counts[importSourceLaneSingle] != 60 ||
				counts[importSourceLaneCoordinator] != 30 ||
				counts[importSourceLaneChild] != 30 {
				t.Fatalf("unexpected saturated lane grant counts: %v", counts)
			}
			t.Logf("saturated grant counts=%v observed lane latency=%v", counts, tc.latency)
		})
	}
}

func TestWB06D35FFairSchedulerContinuousSingleLoad(t *testing.T) {
	gate := importSourceRequestGate{interval: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const singleWorkers, singlePerWorker = 16, 100
	const batchWorkers, batchPerWorker = 4, 20
	const singleTotal = singleWorkers * singlePerWorker
	const coordinatorTotal = batchWorkers * batchPerWorker
	const childTotal = batchWorkers * batchPerWorker

	var workers sync.WaitGroup
	var mu sync.Mutex
	var completed [importSourceLaneCount]int
	var singleAtBatchCompletion int
	var batchCompletionCaptured bool
	errs := make(chan error, singleWorkers+2*batchWorkers)
	startSingles := make(chan struct{})
	firstSinglePermit := make(chan struct{}, 1)

	run := func(lane importSourceLane, count int, start <-chan struct{}, notify chan<- struct{}) {
		defer workers.Done()
		<-start
		for i := 0; i < count; i++ {
			if err := gate.acquireLane(ctx, lane); err != nil {
				errs <- err
				return
			}
			if notify != nil && i == 0 {
				select {
				case notify <- struct{}{}:
				default:
				}
			}
			time.Sleep(500 * time.Microsecond)
			gate.releaseMeasured(http.StatusOK, "", 500*time.Microsecond)
			mu.Lock()
			completed[lane]++
			if !batchCompletionCaptured &&
				completed[importSourceLaneCoordinator] == coordinatorTotal &&
				completed[importSourceLaneChild] == childTotal {
				singleAtBatchCompletion = completed[importSourceLaneSingle]
				batchCompletionCaptured = true
			}
			mu.Unlock()
		}
	}

	for i := 0; i < singleWorkers; i++ {
		workers.Add(1)
		go run(importSourceLaneSingle, singlePerWorker, startSingles, firstSinglePermit)
	}
	close(startSingles)
	select {
	case <-firstSinglePermit:
	case <-ctx.Done():
		t.Fatal("single lane did not receive its first permit")
	}

	startBatch := make(chan struct{})
	for i := 0; i < batchWorkers; i++ {
		workers.Add(2)
		go run(importSourceLaneCoordinator, batchPerWorker, startBatch, nil)
		go run(importSourceLaneChild, batchPerWorker, startBatch, nil)
	}
	close(startBatch)
	workers.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if completed[importSourceLaneSingle] != singleTotal ||
		completed[importSourceLaneCoordinator] != coordinatorTotal ||
		completed[importSourceLaneChild] != childTotal {
		t.Fatalf("incomplete sustained load: single=%d coordinator=%d child=%d",
			completed[importSourceLaneSingle], completed[importSourceLaneCoordinator], completed[importSourceLaneChild])
	}
	if !batchCompletionCaptured || singleAtBatchCompletion <= 0 || singleAtBatchCompletion >= singleTotal {
		t.Fatalf("batch lanes did not finish while single backlog remained: single_at_batch_completion=%d total_single=%d",
			singleAtBatchCompletion, singleTotal)
	}
	t.Logf("continuous backlog: single=%d/%d before both batch lanes completed; coordinator=%d/%d child=%d/%d",
		singleAtBatchCompletion, singleTotal, coordinatorTotal, coordinatorTotal, childTotal, childTotal)
}
