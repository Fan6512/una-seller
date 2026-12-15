package meli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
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

func TestWB06D35CFamilyMappingProofReadsEachMissingMemberOnce(t *testing.T) {
	owner := "11111111-1111-4111-8111-111111111111"
	preloaded := map[string][]importUPMapping{
		"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")},
	}
	responses := map[string][]importUPMapping{
		"/marketplace/user-products/U2/mapping": {copyBatchProofTestMapping("U2", "CBT20", "MLB20")},
		"/marketplace/user-products/U3/mapping": {copyBatchProofTestMapping("U3", "CBT30", "MLA30")},
	}
	calls := map[string]int{}
	get := func(path string, target any) error {
		calls[path]++
		rows, ok := responses[path]
		if !ok {
			return fmt.Errorf("unexpected mapping GET %s", path)
		}
		raw, err := json.Marshal(rows)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, target)
	}
	proof, err := (&copyBatchFamilyProgress{}).readCopyBatchFamilyMappingProof(owner, "100", "500", []string{"U1", "U2", "U3"}, get, preloaded, time.Now())
	if err != nil || validateCopyBatchFamilyProof(proof) != nil {
		t.Fatalf("Family proof mapping read failed: %v", err)
	}
	if calls["/marketplace/user-products/U1/mapping"] != 0 ||
		calls["/marketplace/user-products/U2/mapping"] != 1 ||
		calls["/marketplace/user-products/U3/mapping"] != 1 {
		t.Fatalf("preloaded/sibling mapping GET counts=%v", calls)
	}

	providerErr := errors.New("synthetic sibling mapping failure")
	failureCalls := map[string]int{}
	failingGet := func(path string, _ any) error {
		failureCalls[path]++
		return providerErr
	}
	if _, err := (&copyBatchFamilyProgress{}).readCopyBatchFamilyMappingProof(owner, "100", "500", []string{"U1", "U2"}, failingGet, preloaded, time.Now()); !errors.Is(err, providerErr) {
		t.Fatalf("provider mapping failure was not propagated: %v", err)
	}
	if failureCalls["/marketplace/user-products/U1/mapping"] != 0 ||
		failureCalls["/marketplace/user-products/U2/mapping"] != 1 {
		t.Fatalf("failed mapping read counts=%v", failureCalls)
	}
}

func TestWB06D35CFamilyMemberResume(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	members := []string{"U3", "U1", "U2"}
	preloaded := map[string][]importUPMapping{"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")}}
	observed := time.Now().UTC()
	var progress copyBatchFamilyProgress
	get := func(path string, target any) error {
		switch path {
		case "/marketplace/user-products/U2/mapping":
			*target.(*[]importUPMapping) = []importUPMapping{copyBatchProofTestMapping("U2", "CBT20", "MLM20")}
			return nil
		case "/marketplace/user-products/U3/mapping":
			return ErrCopyBatchCoordinatorStepYield
		}
		t.Fatalf("unexpected GET %s", path)
		return nil
	}
	_, err := progress.readCopyBatchFamilyMappingProof(owner, "100", "500", members, get, preloaded, observed)
	if !errors.Is(err, ErrCopyBatchCoordinatorStepYield) || progress.Prefix == nil || len(progress.Prefix.Mappings) != 2 ||
		validateCopyBatchFamilyProof(*progress.Prefix) == nil {
		t.Fatalf("expected incomplete prefix after two members: %v", err)
	}
	raw, err := json.Marshal(progress)
	if err != nil {
		t.Fatal(err)
	}
	restore := func() copyBatchFamilyProgress {
		var restored copyBatchFamilyProgress
		if err := json.Unmarshal(raw, &restored); err != nil {
			t.Fatal(err)
		}
		return restored
	}
	for _, change := range []string{"digest", "membership", "selected", "merchant"} {
		t.Run(change, func(t *testing.T) {
			saved := restore()
			current := slices.Clone(members)
			merchant, selected := "100", preloaded
			switch change {
			case "digest":
				saved.Prefix.Mappings[1].Aliases[0].ItemID = "MLM21"
			case "membership":
				current[0] = "U4"
			case "selected":
				selected = map[string][]importUPMapping{"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM12")}}
			case "merchant":
				merchant = "101"
			}
			_, err := saved.readCopyBatchFamilyMappingProof(owner, merchant, "500", current, func(string, any) error {
				t.Fatal("GET after identity drift")
				return nil
			}, selected, observed)
			if !errors.Is(err, ErrListingIdentity) || saved.Prefix != nil {
				t.Fatalf("stale prefix reused: %v", err)
			}
		})
	}
	saved := restore()
	calls := 0
	proof, err := saved.readCopyBatchFamilyMappingProof(owner, "100", "500", members, func(path string, target any) error {
		calls++
		if path != "/marketplace/user-products/U3/mapping" {
			t.Fatalf("unexpected replay %s", path)
		}
		*target.(*[]importUPMapping) = []importUPMapping{copyBatchProofTestMapping("U3", "CBT30", "MLM30")}
		return nil
	}, preloaded, observed.Add(time.Hour))
	if err != nil || calls != 1 || saved.Prefix != nil || !proof.ObservedAt.Equal(observed) || validateCopyBatchFamilyProof(proof) != nil {
		t.Fatalf("resume calls=%d err=%v", calls, err)
	}
}

func TestWB06D35CSelectedMemberBeyondPausedPrefix(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	members := []string{"U1", "U2", "U3"}
	preloaded := map[string][]importUPMapping{"U3": {copyBatchProofTestMapping("U3", "CBT30", "MLM30")}}
	progress := copyBatchFamilyProgress{SelectedUP: "U3"}
	_, firstErr := progress.readCopyBatchFamilyMappingProof(owner, "100", "500", members,
		func(string, any) error { return ErrCopyBatchCoordinatorStepYield }, preloaded, time.Now().Add(-time.Hour))
	if !errors.Is(firstErr, ErrCopyBatchCoordinatorStepYield) || progress.Prefix != nil || progress.SelectedDigest == "" {
		t.Fatalf("before first member: %v", firstErr)
	}
	get := func(path string, target any) error {
		if path == "/marketplace/user-products/U1/mapping" {
			*target.(*[]importUPMapping) = []importUPMapping{copyBatchProofTestMapping("U1", "CBT10", "MLM10")}
			return nil
		}
		return ErrCopyBatchCoordinatorStepYield
	}
	_, err := progress.readCopyBatchFamilyMappingProof(owner, "100", "500", members, get, preloaded, time.Now())
	if !errors.Is(err, ErrCopyBatchCoordinatorStepYield) || progress.Prefix == nil || len(progress.Prefix.Mappings) != 1 {
		t.Fatalf("missing U1 prefix: %v", err)
	}
	preloaded["U3"][0].Links[0].Item = "MLM31"
	_, err = progress.readCopyBatchFamilyMappingProof(owner, "100", "500", members, func(string, any) error {
		t.Fatal("mapping drift should abort before sibling reads")
		return nil
	}, preloaded, time.Now())
	if !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("changed selected mapping accepted: %v", err)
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
	for member, rows := range mappingsA {
		if !importUPID.MatchString(member) {
			t.Fatalf("invalid fixture member %q", member)
		}
		for _, row := range rows {
			if err := verifyImportUPMapping(row, "100", member); err != nil {
				t.Fatalf("fixture mapping %s/%s failed verification: %v", member, row.Item, err)
			}
			for _, link := range row.Links {
				alias := copyBatchFamilyAliasV1{
					Root: row.Item, ItemID: link.Item, SiteID: link.Site, LogisticType: link.Logistic,
					UserID: copyBatchProofOptionalNumber(link.Seller), SellerID: copyBatchProofOptionalNumber(link.SellerID),
					UserProductID: copyBatchProofOptionalString(link.UP), ParentID: copyBatchProofOptionalString(link.Parent),
					ParentUserID:          copyBatchProofOptionalNumber(link.ParentSeller),
					ParentUserProductID:   copyBatchProofOptionalString(link.ParentUP),
					SitelessUserProductID: copyBatchProofOptionalString(link.Siteless),
				}
				if err := validateCopyBatchFamilyAlias(alias, "100", member); err != nil {
					t.Fatalf("fixture alias %s/%s failed verification: %v", member, link.Item, err)
				}
			}
		}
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

func TestWB06D35CFamilyProofCanonicalCapacity(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	proof, err := copyBatchFamilyProofFromMappings(owner, "100", "500", []string{"U1"},
		map[string][]importUPMapping{"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := canonicalCopyBatchFamilyProofBytes(proof)
	if err != nil {
		t.Fatal(err)
	}
	alias := &proof.Mappings[0].Aliases[0]
	root := alias.Root
	alias.Root = "CBT999"
	proof.Digest = "bad"
	if err := validateCopyBatchFamilyProof(proof); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("invalid identity masked by digest: %v", err)
	}
	alias.Root = root
	alias.LogisticType += strings.Repeat("x", (16<<20)-len(raw))
	if err := sealCopyBatchFamilyProof(&proof); err != nil {
		t.Fatal(err)
	}
	raw, err = canonicalCopyBatchFamilyProofBytes(proof)
	if err != nil || len(raw) != 16<<20 {
		t.Fatalf("exact limit: bytes=%d err=%v", len(raw), err)
	}
	proof.ObservedAt = proof.ObservedAt.In(time.FixedZone("UTC+8", 8*60*60))
	offset, err := canonicalCopyBatchFamilyProofBytes(proof)
	if err != nil || !bytes.Equal(offset, raw) {
		t.Fatalf("offset changed canonical bytes: %d err=%v", len(offset), err)
	}
	alias.LogisticType += "x"
	if err := sealCopyBatchFamilyProof(&proof); !errors.Is(err, ErrCopyBatchCapacityExceeded) || !errors.Is(err, errCopyBatchProofCapacity) || proof.Digest != "" {
		t.Fatalf("oversized proof sealed: %v", err)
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
	for i := 251; i < 501; i++ {
		mappings["U1"] = append(mappings["U1"], copyBatchProofTestMapping("U1", fmt.Sprintf("CBT%d", 1000+i), fmt.Sprintf("MLM%d", 2000+i)))
	}
	if _, err := copyBatchFamilyProofFromMappings(owner, "100", "500", members, mappings, time.Now()); !errors.Is(err, ErrImportSourceIncomplete) {
		t.Fatalf("501 aliases on one UP: %v", err)
	}
	if !slices.Contains(proof.MemberIDs, "U1") {
		t.Fatal("member coverage missing")
	}
}
func TestWB06D35CFamilyProofBindsPlannerAndOptionalIdentityFields(t *testing.T) {
	owner := "11111111-1111-4111-8111-111111111111"
	observed := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	rowsA := map[string][]importUPMapping{
		"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")},
		"U2": {copyBatchProofTestMapping("U2", "CBT20", "MLB20")},
	}
	proofA, err := copyBatchFamilyProofFromMappings(owner, "100", "500", []string{"U1", "U2"}, rowsA, observed)
	if err != nil {
		t.Fatal(err)
	}
	rowsB := map[string][]importUPMapping{
		"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLM10")},
		"U2": {copyBatchProofTestMapping("U2", "CBT20", "MLB20")},
	}
	rowsB["U1"][0].Links[0].Seller = json.Number("202")
	rowsB["U1"][0].Links[0].SellerID = json.Number("202")
	proofB, err := copyBatchFamilyProofFromMappings(owner, "100", "500", []string{"U1", "U2"}, rowsB, observed)
	if err != nil {
		t.Fatal(err)
	}
	candidate := func(proof copyBatchFamilyProofV1) importIdentityCandidate {
		return importIdentityCandidate{
			Key:    ImportSourceKey{Owner: owner, Merchant: "100", Model: "up", ID: "500"},
			Parent: "CBT10", Siteless: "U1", Members: []string{"U1", "U2"},
			Mappings: copyBatchFamilyProofIdentityMappings(proof), FamilyProof: &proof,
		}
	}
	a, b := candidate(proofA), candidate(proofB)
	for _, parent := range []string{"CBT20", "CBT999"} {
		wrong := a
		wrong.Parent = parent
		if validCopyBatchIdentity(owner, "100", wrong) {
			t.Fatalf("selected U1 accepted unrelated parent %s", parent)
		}
	}
	if !validCopyBatchIdentity(owner, "100", a) || !validCopyBatchIdentity(owner, "100", b) {
		t.Fatal("complete Family proof candidate failed planner validation")
	}
	if !copyBatchIdentityConflict(a, b) {
		t.Fatal("optional seller identity difference was omitted from Family conflict comparison")
	}
	later, err := copyBatchFamilyProofFromMappings(owner, "100", "500", []string{"U1", "U2"}, rowsA, observed.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if copyBatchIdentityConflict(a, candidate(later)) {
		t.Fatal("observation time/digest metadata changed semantic identity")
	}
	migrated := candidate(proofA)
	migrated.Parent = "CBT90"
	migrated.Siteless = ""
	migrated.MigratedFrom = "CBT90"
	migrated.Migration = []importMigrationAnchor{
		{Variation: "900001", Parent: "CBT10", UP: "U1"},
		{Variation: "900002", Parent: "CBT20", UP: "U2"},
	}
	if !validCopyBatchIdentity(owner, "100", migrated) {
		t.Fatal("migrated Legacy anchors that are covered by the Family proof were rejected")
	}
	badMigration := migrated
	badMigration.Migration = slices.Clone(migrated.Migration)
	badMigration.Migration[1].Parent = "CBT99"
	if validCopyBatchIdentity(owner, "100", badMigration) {
		t.Fatal("migrated Legacy anchor not present under its UP in Family proof was accepted")
	}
	withoutProof := candidate(proofA)
	withoutProof.FamilyProof = nil
	selection := copyBatchSelection{StoreID: "33333333-3333-4333-8333-333333333333", Site: "MLM", Logistic: "remote", ItemID: "MLM10"}
	resolution := copyBatchResolution{State: copyBatchResolved, Selection: selection, Merchant: "100", Identity: &withoutProof}
	if _, err := planCopyBatchWithFamilyProof(owner, "22222222-2222-4222-8222-222222222222", []copyBatchSelection{selection}, []copyBatchResolution{resolution}); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("release planner accepted UP candidate without Family proof: %v", err)
	}
}
func TestWB06D35CFamilyAggregateAliasBudget(t *testing.T) {
	var members []string
	mappings := map[string][]importUPMapping{}
	for i := 0; i <= importSegmentReads; i++ {
		up := fmt.Sprintf("U%d", i/500+1)
		if i%500 == 0 {
			members = append(members, up)
		}
		mappings[up] = append(mappings[up], copyBatchProofTestMapping(up, fmt.Sprintf("CBT%d", 10000+i), fmt.Sprintf("MLM%d", 20000+i)))
	}
	_, err := copyBatchFamilyProofFromMappings("11111111-1111-4111-8111-111111111111", "100", "500", members, mappings, time.Now())
	if !errors.Is(err, ErrCopyBatchCapacityExceeded) {
		t.Fatalf("aggregate alias limit: %v", err)
	}
}
