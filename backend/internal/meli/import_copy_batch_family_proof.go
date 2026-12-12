package meli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
)

const copyBatchFamilyProofVersion = 1

// copyBatchFamilyProofV1 is the single canonical representation shared by
// direct-UP and migrated-Legacy selections that resolve to the same Family.
// It preserves every optional identity field from the official mapping link;
// source-item validation is deliberately deferred to the complete reader.
type copyBatchFamilyProofV1 struct {
	Version          int                        `json:"version"`
	OwnerID          string                     `json:"owner_id"`
	MerchantID       string                     `json:"merchant_id"`
	FamilyID         string                     `json:"family_id"`
	MemberIDs        []string                   `json:"member_ids"`
	Mappings         []copyBatchFamilyMappingV1 `json:"mappings"`
	CoverageComplete bool                       `json:"coverage_complete"`
	ObservedAt       time.Time                  `json:"observed_at"`
	Digest           string                     `json:"digest"`
}

type copyBatchFamilyMappingV1 struct {
	UPID    string                   `json:"up_id"`
	Roots   []string                 `json:"roots"`
	Aliases []copyBatchFamilyAliasV1 `json:"aliases"`
}

type copyBatchFamilyAliasV1 struct {
	Root                  string  `json:"root"`
	ItemID                string  `json:"item_id"`
	SiteID                string  `json:"site_id"`
	LogisticType          string  `json:"logistic_type"`
	UserID                *string `json:"user_id"`
	SellerID              *string `json:"seller_id"`
	UserProductID         *string `json:"user_product_id"`
	ParentID              *string `json:"parent_id"`
	ParentUserID          *string `json:"parent_user_id"`
	ParentUserProductID   *string `json:"parent_user_product_id"`
	SitelessUserProductID *string `json:"siteless_user_product_id"`
}

type copyBatchFamilyProofDigestV1 struct {
	Version          int                        `json:"version"`
	OwnerID          string                     `json:"owner_id"`
	MerchantID       string                     `json:"merchant_id"`
	FamilyID         string                     `json:"family_id"`
	MemberIDs        []string                   `json:"member_ids"`
	Mappings         []copyBatchFamilyMappingV1 `json:"mappings"`
	CoverageComplete bool                       `json:"coverage_complete"`
	ObservedAt       time.Time                  `json:"observed_at"`
}

type copyBatchFamilyProofSemanticV1 struct {
	Version          int                        `json:"version"`
	OwnerID          string                     `json:"owner_id"`
	MerchantID       string                     `json:"merchant_id"`
	FamilyID         string                     `json:"family_id"`
	MemberIDs        []string                   `json:"member_ids"`
	Mappings         []copyBatchFamilyMappingV1 `json:"mappings"`
	CoverageComplete bool                       `json:"coverage_complete"`
}

func copyBatchProofOptionalString(value string) *string {
	if value == "" {
		return nil
	}
	copy := value
	return &copy
}

func copyBatchProofOptionalNumber(value json.Number) *string {
	if value == "" {
		return nil
	}
	copy := value.String()
	return &copy
}

func copyBatchProofOptionalValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func compareCopyBatchFamilyAlias(a, b copyBatchFamilyAliasV1) int {
	left := []string{a.Root, a.ItemID, a.SiteID, a.LogisticType,
		copyBatchProofOptionalValue(a.UserID), copyBatchProofOptionalValue(a.SellerID),
		copyBatchProofOptionalValue(a.UserProductID), copyBatchProofOptionalValue(a.ParentID),
		copyBatchProofOptionalValue(a.ParentUserID), copyBatchProofOptionalValue(a.ParentUserProductID),
		copyBatchProofOptionalValue(a.SitelessUserProductID)}
	right := []string{b.Root, b.ItemID, b.SiteID, b.LogisticType,
		copyBatchProofOptionalValue(b.UserID), copyBatchProofOptionalValue(b.SellerID),
		copyBatchProofOptionalValue(b.UserProductID), copyBatchProofOptionalValue(b.ParentID),
		copyBatchProofOptionalValue(b.ParentUserID), copyBatchProofOptionalValue(b.ParentUserProductID),
		copyBatchProofOptionalValue(b.SitelessUserProductID)}
	for i := range left {
		if c := strings.Compare(left[i], right[i]); c != 0 {
			return c
		}
	}
	return 0
}

func copyBatchFamilyProofPayload(proof copyBatchFamilyProofV1) copyBatchFamilyProofDigestV1 {
	return copyBatchFamilyProofDigestV1{
		Version: proof.Version, OwnerID: proof.OwnerID, MerchantID: proof.MerchantID,
		FamilyID: proof.FamilyID, MemberIDs: proof.MemberIDs, Mappings: proof.Mappings,
		CoverageComplete: proof.CoverageComplete, ObservedAt: proof.ObservedAt.UTC(),
	}
}

func copyBatchFamilyProofSemanticPayload(proof copyBatchFamilyProofV1) copyBatchFamilyProofSemanticV1 {
	return copyBatchFamilyProofSemanticV1{
		Version: proof.Version, OwnerID: proof.OwnerID, MerchantID: proof.MerchantID,
		FamilyID: proof.FamilyID, MemberIDs: proof.MemberIDs, Mappings: proof.Mappings,
		CoverageComplete: proof.CoverageComplete,
	}
}

// copyBatchFamilyProofFromMappings builds a complete Family proof from one
// mapping response per member. Rows are grouped by UP; all roots and all
// aliases are retained, including optional link identity fields.
func copyBatchFamilyProofFromMappings(owner, merchant, familyID string, members []string, mappings map[string][]importUPMapping, observedAt time.Time) (copyBatchFamilyProofV1, error) {
	if !validUUID(owner) || !sellerID.MatchString(merchant) || !sellerID.MatchString(familyID) ||
		len(members) == 0 || len(members) > 100 || mappings == nil {
		return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
	}
	memberIDs := slices.Clone(members)
	slices.Sort(memberIDs)
	if !validIdentityIDs(memberIDs, importUPID.MatchString) || len(mappings) != len(memberIDs) {
		return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
	}

	proof := copyBatchFamilyProofV1{
		Version: copyBatchFamilyProofVersion, OwnerID: owner, MerchantID: merchant, FamilyID: familyID,
		MemberIDs: memberIDs, Mappings: make([]copyBatchFamilyMappingV1, 0, len(memberIDs)),
		CoverageComplete: true, ObservedAt: observedAt.UTC(),
	}
	if proof.ObservedAt.IsZero() {
		proof.ObservedAt = time.Now().UTC()
	}

	seenRoots := make(map[string]string)
	seenAliases := make(map[string]bool)
	totalAliases := 0
	for _, member := range memberIDs {
		rows, ok := mappings[member]
		if !ok || len(rows) == 0 || len(rows) > 500 {
			return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
		}
		mapping := copyBatchFamilyMappingV1{UPID: member, Roots: make([]string, 0, len(rows)), Aliases: make([]copyBatchFamilyAliasV1, 0)}
		rootAliases := make(map[string]int, len(rows))
		for _, row := range rows {
			if err := verifyImportUPMapping(row, merchant, member); err != nil {
				return copyBatchFamilyProofV1{}, err
			}
			if !listingID.MatchString(row.Item) || !strings.HasPrefix(row.Item, "CBT") || len(row.Links) == 0 {
				return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
			}
			if _, exists := seenRoots[row.Item]; exists {
				return copyBatchFamilyProofV1{}, ErrListingIdentity
			}
			seenRoots[row.Item] = member
			mapping.Roots = append(mapping.Roots, row.Item)
			for _, link := range row.Links {
				if !listingID.MatchString(link.Item) || len(link.Site) != 3 || link.Site == "CBT" ||
					!strings.HasPrefix(link.Item, link.Site) || link.Logistic == "" ||
					strings.TrimSpace(link.Logistic) != link.Logistic {
					return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
				}
				if seenAliases[link.Item] {
					return copyBatchFamilyProofV1{}, ErrListingIdentity
				}
				alias := copyBatchFamilyAliasV1{
					Root: row.Item, ItemID: link.Item, SiteID: link.Site, LogisticType: link.Logistic,
					UserID: copyBatchProofOptionalNumber(link.Seller), SellerID: copyBatchProofOptionalNumber(link.SellerID),
					UserProductID: copyBatchProofOptionalString(link.UP), ParentID: copyBatchProofOptionalString(link.Parent),
					ParentUserID:          copyBatchProofOptionalNumber(link.ParentSeller),
					ParentUserProductID:   copyBatchProofOptionalString(link.ParentUP),
					SitelessUserProductID: copyBatchProofOptionalString(link.Siteless),
				}
				if err := validateCopyBatchFamilyAlias(alias, merchant, member); err != nil {
					return copyBatchFamilyProofV1{}, err
				}
				seenAliases[link.Item] = true
				rootAliases[row.Item]++
				mapping.Aliases = append(mapping.Aliases, alias)
				totalAliases++
				if len(mapping.Aliases) > copyBatchMaxFamilyAliases || totalAliases > copyBatchMaxFamilyAliases {
					return copyBatchFamilyProofV1{}, errCopyBatchFamilyAliasCapacity
				}
			}
		}
		slices.Sort(mapping.Roots)
		slices.SortFunc(mapping.Aliases, compareCopyBatchFamilyAlias)
		for _, root := range mapping.Roots {
			if rootAliases[root] == 0 {
				return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
			}
		}
		if !validIdentityIDs(mapping.Roots, func(id string) bool { return strings.HasPrefix(id, "CBT") && listingID.MatchString(id) }) {
			return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
		}
		proof.Mappings = append(proof.Mappings, mapping)
	}
	if len(seenRoots) == 0 || len(seenAliases) == 0 {
		return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
	}
	if err := sealCopyBatchFamilyProof(&proof); err != nil {
		return copyBatchFamilyProofV1{}, err
	}
	return proof, nil
}

// A row-local cursor inside the coordinator checkpoint. The validated prefix
// length is the next member ordinal. Partial coverage is never a usable proof.
type copyBatchFamilyProgress struct {
	SelectedDigest string                  `json:"selected_digest"`
	SelectedUP     string                  `json:"selected_up"`
	Parent         string                  `json:"parent"`
	Selection      copyBatchSelection      `json:"selection"`
	AccessHash     [32]byte                `json:"access_hash"`
	MarketsHash    [32]byte                `json:"markets_hash"`
	Prefix         *copyBatchFamilyProofV1 `json:"prefix"`
}

func (progress *copyBatchFamilyProgress) readCopyBatchFamilyMappingProof(owner, merchant, familyID string, members []string, get importGetter, preloaded map[string][]importUPMapping, observedAt time.Time) (copyBatchFamilyProofV1, error) {
	if get == nil || !validUUID(owner) || !sellerID.MatchString(merchant) || !sellerID.MatchString(familyID) ||
		len(members) == 0 || len(members) > 100 || observedAt.IsZero() {
		return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
	}
	members = slices.Clone(members)
	slices.Sort(members)
	if !validIdentityIDs(members, importUPID.MatchString) {
		return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
	}
	proof := copyBatchFamilyProofV1{Version: copyBatchFamilyProofVersion, OwnerID: owner,
		MerchantID: merchant, FamilyID: familyID, MemberIDs: members, ObservedAt: observedAt.UTC()}
	if saved := progress.Prefix; saved != nil {
		progress.Prefix = nil
		if saved.OwnerID != owner || saved.MerchantID != merchant || saved.FamilyID != familyID ||
			!slices.Equal(saved.MemberIDs, members) || saved.CoverageComplete || len(saved.Mappings) == 0 ||
			len(saved.Mappings) >= len(members) {
			return copyBatchFamilyProofV1{}, ErrListingIdentity
		}
		// ObservedAt is the oldest planning observation, never the time
		// coverage finished. Resuming cannot refresh the evidence age.
		proof = *saved
		if err := sealCopyBatchMappingCoverage(&proof, false); err != nil {
			return copyBatchFamilyProofV1{}, err
		}
		if proof.Digest != saved.Digest {
			return copyBatchFamilyProofV1{}, ErrListingIdentity
		}
	}
	// The selected member can sort after the pause. Compare its fresh mapping
	// before fetching any siblings, even when it is outside the saved prefix.
	if progress.SelectedUP != "" {
		selected := progress.SelectedUP
		if !slices.Contains(members, selected) {
			return copyBatchFamilyProofV1{}, ErrListingIdentity
		}
		one, err := copyBatchFamilyProofFromMappings(owner, merchant, familyID, []string{selected},
			map[string][]importUPMapping{selected: preloaded[selected]}, proof.ObservedAt)
		if err != nil {
			return copyBatchFamilyProofV1{}, err
		}
		// Only a saved prefix retains the timestamp included in this digest.
		// A yield before member zero starts a fresh observation on retry.
		if len(proof.Mappings) > 0 && progress.SelectedDigest != one.Digest {
			return copyBatchFamilyProofV1{}, ErrListingIdentity
		}
		progress.SelectedDigest = one.Digest
	}
	// Reuse validated siblings for planning only. A complete fresh proof
	// remains mandatory before product commit.
	for i, member := range members {
		rows, cached := preloaded[member]
		if i < len(proof.Mappings) && !cached {
			continue
		}
		if !cached {
			err := get("/marketplace/user-products/"+member+"/mapping", &rows)
			if err != nil {
				if i > 0 && errors.Is(err, ErrCopyBatchCoordinatorStepYield) {
					if err := sealCopyBatchMappingCoverage(&proof, false); err != nil {
						return copyBatchFamilyProofV1{}, err
					}
					progress.Prefix = &proof
				}
				return copyBatchFamilyProofV1{}, err
			}
		}
		one, err := copyBatchFamilyProofFromMappings(owner, merchant, familyID, []string{member},
			map[string][]importUPMapping{member: rows}, proof.ObservedAt)
		if err != nil {
			return copyBatchFamilyProofV1{}, err
		}
		if i < len(proof.Mappings) {
			// A fresh selected-UP mapping must still agree with the saved prefix.
			old, err := json.Marshal(proof.Mappings[i])
			if err != nil {
				return copyBatchFamilyProofV1{}, err
			}
			fresh, err := json.Marshal(one.Mappings[0])
			if err != nil || !bytes.Equal(old, fresh) {
				return copyBatchFamilyProofV1{}, ErrListingIdentity
			}
			continue
		}
		proof.Mappings = append(proof.Mappings, one.Mappings[0])
	}
	proof.CoverageComplete = true
	if err := sealCopyBatchFamilyProof(&proof); err != nil {
		return copyBatchFamilyProofV1{}, err
	}
	return proof, nil
}

func validateCopyBatchFamilyAlias(alias copyBatchFamilyAliasV1, merchant, member string) error {
	if alias.Root == "" || alias.ItemID == "" || alias.SiteID == "" || alias.LogisticType == "" ||
		!listingID.MatchString(alias.Root) || !strings.HasPrefix(alias.Root, "CBT") ||
		!listingID.MatchString(alias.ItemID) || len(alias.SiteID) != 3 || alias.SiteID == "CBT" ||
		!strings.HasPrefix(alias.ItemID, alias.SiteID) || strings.TrimSpace(alias.LogisticType) != alias.LogisticType {
		return ErrImportSourceIncomplete
	}
	if alias.UserID != nil && !sellerID.MatchString(*alias.UserID) {
		return ErrListingIdentity
	}
	if alias.SellerID != nil && !sellerID.MatchString(*alias.SellerID) {
		return ErrListingIdentity
	}
	if alias.UserID != nil && alias.SellerID != nil && *alias.UserID != *alias.SellerID {
		return ErrListingIdentity
	}
	if alias.UserProductID != nil && (len(*alias.UserProductID) > 128 || strings.TrimSpace(*alias.UserProductID) != *alias.UserProductID) {
		return ErrListingIdentity
	}
	if alias.ParentID != nil && *alias.ParentID != alias.Root {
		return ErrListingIdentity
	}
	if alias.ParentUserID != nil && *alias.ParentUserID != merchant {
		return ErrListingIdentity
	}
	if alias.ParentUserProductID != nil && *alias.ParentUserProductID != expectedCBTParentUPID(member) {
		return ErrListingIdentity
	}
	if alias.SitelessUserProductID != nil && *alias.SitelessUserProductID != member {
		return ErrListingIdentity
	}
	return nil
}

func sealCopyBatchFamilyProof(proof *copyBatchFamilyProofV1) error {
	return sealCopyBatchMappingCoverage(proof, true)
}

func sealCopyBatchMappingCoverage(proof *copyBatchFamilyProofV1, complete bool) error {
	if proof == nil {
		return ErrImportSourceIncomplete
	}
	proof.Digest = ""
	if err := validateCopyBatchFamilyProofStructure(*proof, complete); err != nil {
		return err
	}
	raw, err := json.Marshal(copyBatchFamilyProofPayload(*proof))
	if err != nil {
		return err
	}
	// V1 adds exactly one fixed-size hex digest field to the canonical payload.
	const digestBytes = len(`,"digest":""`) + 2*sha256.Size
	if len(raw)+digestBytes > copyBatchMaxEvidenceBytes {
		return errCopyBatchProofCapacity
	}
	digest := sha256.Sum256(raw)
	proof.Digest = hex.EncodeToString(digest[:])
	return nil
}

func validateCopyBatchFamilyProofStructure(proof copyBatchFamilyProofV1, complete bool) error {
	if proof.Version != copyBatchFamilyProofVersion || !validUUID(proof.OwnerID) ||
		!sellerID.MatchString(proof.MerchantID) || !sellerID.MatchString(proof.FamilyID) ||
		proof.CoverageComplete != complete || proof.ObservedAt.IsZero() ||
		len(proof.MemberIDs) == 0 || len(proof.MemberIDs) > 100 ||
		!validIdentityIDs(proof.MemberIDs, importUPID.MatchString) ||
		len(proof.Mappings) == 0 || len(proof.Mappings) > len(proof.MemberIDs) ||
		complete != (len(proof.Mappings) == len(proof.MemberIDs)) {
		return ErrImportSourceIncomplete
	}
	seenRoots, seenAliases := map[string]bool{}, map[string]bool{}
	totalAliases := 0
	for i, mapping := range proof.Mappings {
		totalAliases += len(mapping.Aliases)
		if totalAliases > copyBatchMaxFamilyAliases {
			return errCopyBatchFamilyAliasCapacity
		}
		if mapping.UPID != proof.MemberIDs[i] || len(mapping.Roots) == 0 || len(mapping.Roots) > copyBatchMaxFamilyAliases ||
			len(mapping.Aliases) == 0 || len(mapping.Aliases) > copyBatchMaxFamilyAliases ||
			!validIdentityIDs(mapping.Roots, func(id string) bool { return strings.HasPrefix(id, "CBT") && listingID.MatchString(id) }) {
			return ErrImportSourceIncomplete
		}
		rootAliases := make(map[string]int, len(mapping.Roots))
		for _, root := range mapping.Roots {
			if seenRoots[root] {
				return ErrListingIdentity
			}
			seenRoots[root] = true
		}
		for j, alias := range mapping.Aliases {
			if j > 0 && compareCopyBatchFamilyAlias(mapping.Aliases[j-1], alias) >= 0 {
				return ErrImportSourceIncomplete
			}
			if !slices.Contains(mapping.Roots, alias.Root) || seenAliases[alias.ItemID] {
				return ErrListingIdentity
			}
			if err := validateCopyBatchFamilyAlias(alias, proof.MerchantID, mapping.UPID); err != nil {
				return err
			}
			seenAliases[alias.ItemID] = true
			rootAliases[alias.Root]++
		}
		for _, root := range mapping.Roots {
			if rootAliases[root] == 0 {
				return ErrImportSourceIncomplete
			}
		}
	}
	return nil
}

func validateCopyBatchFamilyProof(proof copyBatchFamilyProofV1) error {
	expected := proof.Digest
	if err := sealCopyBatchFamilyProof(&proof); err != nil {
		return err
	}
	if len(expected) != 2*sha256.Size {
		return ErrImportSourceIncomplete
	}
	if _, err := hex.DecodeString(expected); err != nil || strings.ToLower(expected) != expected {
		return ErrImportSourceIncomplete
	}
	if proof.Digest != expected {
		return ErrListingIdentity
	}
	return nil
}

func canonicalCopyBatchFamilyProofBytes(proof copyBatchFamilyProofV1) ([]byte, error) {
	if err := validateCopyBatchFamilyProof(proof); err != nil {
		return nil, err
	}
	// Match the UTC payload used for both the digest and byte accounting.
	proof.ObservedAt = proof.ObservedAt.UTC()
	return json.Marshal(proof)
}

func decodeCopyBatchFamilyProof(raw []byte) (copyBatchFamilyProofV1, error) {
	var proof copyBatchFamilyProofV1
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&proof); err != nil {
		return copyBatchFamilyProofV1{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
	}
	if err := validateCopyBatchFamilyProof(proof); err != nil {
		return copyBatchFamilyProofV1{}, err
	}
	return proof, nil
}

// Semantic comparison intentionally ignores observation time and digest
// metadata while retaining every member/root/alias and optional identity field.
func copyBatchFamilyProofSemanticEqual(a, b copyBatchFamilyProofV1) bool {
	left, leftErr := json.Marshal(copyBatchFamilyProofSemanticPayload(a))
	right, rightErr := json.Marshal(copyBatchFamilyProofSemanticPayload(b))
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}

func copyBatchFamilyProofIdentityMappings(proof copyBatchFamilyProofV1) []importIdentityMapping {
	mappings := make([]importIdentityMapping, 0, len(proof.Mappings))
	for _, familyMapping := range proof.Mappings {
		mapping := importIdentityMapping{
			UP: familyMapping.UPID, Roots: slices.Clone(familyMapping.Roots), Complete: true,
			Aliases: make([]importIdentityAlias, 0, len(familyMapping.Aliases)),
		}
		for _, alias := range familyMapping.Aliases {
			mapping.Aliases = append(mapping.Aliases, importIdentityAlias{
				Root: alias.Root, Item: alias.ItemID, Site: alias.SiteID, Logistic: alias.LogisticType,
			})
		}
		sortIdentityMapping(&mapping)
		mappings = append(mappings, mapping)
	}
	return mappings
}

func copyBatchFamilyProofFromImportSource(owner, merchant string, source ImportSource, observedAt time.Time) (copyBatchFamilyProofV1, error) {
	if source.Key.Owner != owner || source.Key.Merchant != merchant || source.Key.Model != "up" ||
		!sellerID.MatchString(source.Key.ID) || len(source.Variants) == 0 || len(source.Variants) > 100 {
		return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
	}
	members := make([]string, 0, len(source.Variants))
	mappings := make(map[string][]importUPMapping, len(source.Variants))
	for _, variant := range source.Variants {
		up := variant.UP.ID
		if !importUPID.MatchString(up) || variant.UP.Seller.String() != merchant ||
			variant.UP.Family.String() != source.Key.ID || len(variant.Parents) == 0 {
			return copyBatchFamilyProofV1{}, ErrListingIdentity
		}
		if _, exists := mappings[up]; exists {
			return copyBatchFamilyProofV1{}, ErrListingIdentity
		}
		members = append(members, up)

		rootIndexes := make(map[string]int, len(variant.Parents))
		for _, parent := range variant.Parents {
			if !listingID.MatchString(parent.ID) || !strings.HasPrefix(parent.ID, "CBT") ||
				parent.Site != "CBT" || parent.Seller.String() != merchant ||
				(parent.Siteless != "" && parent.Siteless != up) ||
				(parent.UP != "" && parent.UP != expectedCBTParentUPID(up)) ||
				(parent.Family != "" && parent.Family.String() != source.Key.ID) {
				return copyBatchFamilyProofV1{}, ErrListingIdentity
			}
			if _, exists := rootIndexes[parent.ID]; exists {
				return copyBatchFamilyProofV1{}, ErrListingIdentity
			}
			rootIndexes[parent.ID] = len(mappings[up])
			mappings[up] = append(mappings[up], importUPMapping{
				Item: parent.ID, UP: expectedCBTParentUPID(up), ParentUP: expectedCBTParentUPID(up),
				Owner: variant.UP.Seller, Site: "CBT", Siteless: up, Links: []importLink{},
			})
		}
		if len(variant.Aliases) == 0 {
			return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
		}
		for _, alias := range variant.Aliases {
			root, err := importParent(alias.Item)
			if err != nil {
				return copyBatchFamilyProofV1{}, err
			}
			index, ok := rootIndexes[root]
			if !ok {
				return copyBatchFamilyProofV1{}, ErrListingIdentity
			}
			link := alias.identityLink
			if link.Item == "" || link.Item != alias.Item.ID || link.Site != alias.Item.Site ||
				link.Logistic != alias.Item.Logistic || !listingID.MatchString(alias.Item.ID) ||
				len(alias.Item.Site) != 3 || alias.Item.Site == "CBT" ||
				!strings.HasPrefix(alias.Item.ID, alias.Item.Site) || alias.Item.Logistic == "" ||
				!sellerID.MatchString(alias.Item.Seller.String()) ||
				!strings.HasPrefix(alias.Item.UP, alias.Item.Site+"U") ||
				!sellerID.MatchString(strings.TrimPrefix(alias.Item.UP, alias.Item.Site+"U")) ||
				(alias.Item.Family != "" && alias.Item.Family.String() != source.Key.ID) ||
				!validImportLink(link, alias.Item, root, merchant, up) {
				return copyBatchFamilyProofV1{}, ErrListingIdentity
			}
			mappings[up][index].Links = append(mappings[up][index].Links, link)
		}
		for _, mapping := range mappings[up] {
			if len(mapping.Links) == 0 {
				return copyBatchFamilyProofV1{}, ErrImportSourceIncomplete
			}
		}
	}
	return copyBatchFamilyProofFromMappings(owner, merchant, source.Key.ID, members, mappings, observedAt)
}
