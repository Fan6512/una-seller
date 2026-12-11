package meli

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func copyBatchProofTestMapping(member, root, item string) importUPMapping {
	site := item[:3]
	return importUPMapping{
		Item: root, UP: expectedCBTParentUPID(member), ParentUP: expectedCBTParentUPID(member),
		Owner: json.Number("100"), Site: "CBT", Siteless: member,
		Links: []importLink{{
			Item: item, Site: site, Logistic: "remote", Seller: json.Number("201"),
			SellerID: json.Number("201"), UP: site + "U" + member[1:],
			Parent: root, ParentSeller: json.Number("100"),
			ParentUP: expectedCBTParentUPID(member), Siteless: member,
		}},
	}
}

func TestWB06D35CFamilyProofCanonicalAndOptionalFields(t *testing.T) {
	observed := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	mappingsA := map[string][]importUPMapping{
		"U1": {
			copyBatchProofTestMapping("U1", "CBT10", "MLM10"),
			copyBatchProofTestMapping("U1", "CBT11", "MLM11"),
		},
		"U2": {copyBatchProofTestMapping("U2", "CBT20", "MLB20")},
	}
	first, err := copyBatchFamilyProofFromMappings("11111111-1111-4111-8111-111111111111", "100", "500",
		[]string{"U2", "U1"}, mappingsA, observed)
	if err != nil {
		t.Fatal(err)
	}
	mappingsB := map[string][]importUPMapping{
		"U2": {copyBatchProofTestMapping("U2", "CBT20", "MLB20")},
		"U1": {
			copyBatchProofTestMapping("U1", "CBT11", "MLM11"),
			copyBatchProofTestMapping("U1", "CBT10", "MLM10"),
		},
	}
	second, err := copyBatchFamilyProofFromMappings("11111111-1111-4111-8111-111111111111", "100", "500",
		[]string{"U1", "U2"}, mappingsB, observed)
	if err != nil {
		t.Fatal(err)
	}
	if first.Digest != second.Digest || !copyBatchFamilyProofSemanticEqual(first, second) {
		t.Fatal("mapping response order changed canonical Family proof")
	}
	if err := validateCopyBatchFamilyProof(first); err != nil {
		t.Fatalf("sealed proof did not validate: %v", err)
	}
	encoded, err := canonicalCopyBatchFamilyProofBytes(first)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeCopyBatchFamilyProof(encoded)
	if err != nil || !copyBatchFamilyProofSemanticEqual(first, decoded) {
		t.Fatalf("strict proof round-trip failed: %v", err)
	}
	if decoded.Mappings[0].Aliases[0].UserID == nil || *decoded.Mappings[0].Aliases[0].UserID != "201" ||
		decoded.Mappings[0].Aliases[0].ParentUserProductID == nil ||
		*decoded.Mappings[0].Aliases[0].ParentUserProductID != "CBTU1" {
		t.Fatal("optional link identity fields were not retained")
	}
	later, err := copyBatchFamilyProofFromMappings("11111111-1111-4111-8111-111111111111", "100", "500",
		[]string{"U1", "U2"}, mappingsB, observed.Add(time.Hour))
	if err != nil || !copyBatchFamilyProofSemanticEqual(first, later) || first.Digest == later.Digest {
		t.Fatalf("semantic equality must ignore observation metadata: %v", err)
	}
}

func TestWB06D35CFamilyProofRejectsIncompleteAndConflictingCoverage(t *testing.T) {
	owner := "11111111-1111-4111-8111-111111111111"
	observed := time.Now().UTC()
	base := map[string][]importUPMapping{
		"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")},
		"U2": {copyBatchProofTestMapping("U2", "CBT20", "MLB20")},
	}
	if _, err := copyBatchFamilyProofFromMappings(owner, "100", "500", []string{"U1", "U2"}, map[string][]importUPMapping{"U1": base["U1"]}, observed); !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("missing member mapping accepted: %v", err)
	}
	duplicateRoot := map[string][]importUPMapping{
		"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")},
		"U2": {copyBatchProofTestMapping("U2", "CBT10", "MLB20")},
	}
	if _, err := copyBatchFamilyProofFromMappings(owner, "100", "500", []string{"U1", "U2"}, duplicateRoot, observed); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("cross-member root collision accepted: %v", err)
	}
	duplicateAlias := map[string][]importUPMapping{
		"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")},
		"U2": {copyBatchProofTestMapping("U2", "CBT20", "MLM10")},
	}
	if _, err := copyBatchFamilyProofFromMappings(owner, "100", "500", []string{"U1", "U2"}, duplicateAlias, observed); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("Family-wide alias collision accepted: %v", err)
	}
	badOptional := map[string][]importUPMapping{
		"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")},
	}
	badOptional["U1"][0].Links[0].ParentSeller = json.Number("999")
	if _, err := copyBatchFamilyProofFromMappings(owner, "100", "500", []string{"U1"}, badOptional, observed); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("foreign parent_user_id accepted: %v", err)
	}
}

func TestWB06D35CFamilyProofUsesPerUPAliasLimit(t *testing.T) {
	owner := "11111111-1111-4111-8111-111111111111"
	members := []string{"U1", "U2"}
	mappings := map[string][]importUPMapping{"U1": {}, "U2": {}}
	for i := 0; i < 251; i++ {
		root := fmt.Sprintf("CBT%d", 1000+i)
		item := fmt.Sprintf("MLM%d", 2000+i)
		row := copyBatchProofTestMapping("U1", root, item)
		mappings["U1"] = append(mappings["U1"], row)
	}
	for i := 0; i < 250; i++ {
		root := fmt.Sprintf("CBT%d", 3000+i)
		item := fmt.Sprintf("MLB%d", 4000+i)
		row := copyBatchProofTestMapping("U2", root, item)
		row.Links[0].Site = "MLB"
		row.Links[0].UP = "MLBU2"
		mappings["U2"] = append(mappings["U2"], row)
	}
	proof, err := copyBatchFamilyProofFromMappings(owner, "100", "500", members, mappings, time.Now().UTC())
	if err != nil || len(proof.Mappings[0].Aliases)+len(proof.Mappings[1].Aliases) != 501 {
		t.Fatalf("Family aggregate over 500 aliases was incorrectly rejected: aliases=%d err=%v",
			len(proof.Mappings[0].Aliases)+len(proof.Mappings[1].Aliases), err)
	}
	seen := map[string]bool{}
	counts := map[string]int{}
	for i := 0; i < 500; i++ {
		up := "U1"
		if i >= 250 {
			up = "U2"
		}
		item := fmt.Sprintf("MLX%d", i+1)
		if err := reserveImportAlias(seen, counts, up, item); err != nil {
			t.Fatalf("per-UP reservation %d failed: %v", i, err)
		}
	}
	if err := reserveImportAlias(seen, counts, "U1", "MLX9999"); !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("501st alias for one UP accepted: %v", err)
	}
	if err := reserveImportAlias(seen, counts, "U2", "MLX9999"); err != nil {
		t.Fatalf("independent UP budget should remain available: %v", err)
	}
	if err := reserveImportAlias(seen, counts, "U3", "MLX1"); !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("duplicate Family-wide alias accepted: %v", err)
	}
	if !slices.Contains(proof.MemberIDs, "U1") {
		t.Fatal("member coverage missing")
	}
}

func TestWB06D35CFamilyProofReusesPreloadedMemberMapping(t *testing.T) {
	owner := "11111111-1111-4111-8111-111111111111"
	observed := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	preloaded := map[string][]importUPMapping{
		"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")},
	}
	calls := 0
	get := func(path string, target any) error {
		calls++
		if path != "/marketplace/user-products/U2/mapping" {
			t.Fatalf("unexpected provider path: %s", path)
		}
		rows := []importUPMapping{copyBatchProofTestMapping("U2", "CBT20", "MLB20")}
		raw, err := json.Marshal(rows)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, target)
	}
	proof, err := readCopyBatchFamilyMappingProof(owner, "100", "500", []string{"U1", "U2"}, get, preloaded, observed)
	if err != nil || calls != 1 || len(proof.Mappings) != 2 {
		t.Fatalf("preloaded member mapping was fetched again or proof incomplete: calls=%d proof=%+v err=%v", calls, proof, err)
	}
}
