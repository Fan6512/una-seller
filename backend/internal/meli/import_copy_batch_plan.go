package meli

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// Only internal, authorization-bound resolver results may enter this pure
// planner. No HTTP API accepts these fields. Merchant == "" is unpartitioned.
type copyBatchResolutionState string

const (
	copyBatchResolved           copyBatchResolutionState = "resolved"
	copyBatchMerchantUnresolved copyBatchResolutionState = "merchant_unresolved"
	copyBatchUnpartitioned      copyBatchResolutionState = "unpartitioned"
	copyBatchRejected           copyBatchResolutionState = "rejected"
)

type copyBatchResolution struct {
	State       copyBatchResolutionState
	Cause       error
	Selection   copyBatchSelection
	Merchant    string
	Identity    *importIdentityCandidate
	ObservedAt  time.Time
	AccessHash  [32]byte
	MarketsHash [32]byte
}

type copyBatchPlan struct {
	Groups     []copyBatchPlannedGroup
	Unresolved []copyBatchResolution
	Rejected   []copyBatchResolution
}

type copyBatchGroupKey struct {
	Batch  string
	Source ImportSourceKey
}

type copyBatchPlannedGroup struct {
	Key            copyBatchGroupKey
	Representative copyBatchSelection
	Selections     []copyBatchSelection
	Blocked        bool
	BlockReasons   []string
}

// A joined error can contain a step-yield sentinel without being a safe
// resume boundary (for example, an ambiguous reservation plus another cause).
// Only a single, unambiguous yield may bypass normal unresolved barriers.
func isJoinedCopyBatchError(err error) bool {
	var joined interface{ Unwrap() []error }
	return errors.As(err, &joined)
}

func isUnambiguousCopyBatchStepYield(err error) bool {
	return err != nil && errors.Is(err, ErrCopyBatchCoordinatorStepYield) &&
		!errors.Is(err, errCopyBatchGETReservationUnknown) &&
		!errors.Is(err, errCopyBatchCoordinatorLeaseLost) &&
		!isJoinedCopyBatchError(err)
}

// This is a preliminary read plan, not a claim/commit authorization. Even
// unblocked groups need complete source reads and fresh anchor validation.
func planCopyBatchWithFamilyProof(owner, batch string, selections []copyBatchSelection, resolutions []copyBatchResolution) (copyBatchPlan, error) {
	for _, resolution := range resolutions {
		if resolution.State == copyBatchResolved && resolution.Identity != nil &&
			resolution.Identity.Key.Model == "up" && resolution.Identity.FamilyProof == nil {
			return copyBatchPlan{}, ErrListingIdentity
		}
	}
	return planCopyBatch(owner, batch, selections, resolutions)
}

func planCopyBatch(owner, batch string, selections []copyBatchSelection, resolutions []copyBatchResolution) (copyBatchPlan, error) {
	if !validUUID(owner) || !validUUID(batch) {
		return copyBatchPlan{}, errCopyBatchSelection
	}
	normalized, _, err := normalizeCopyBatchSelections(selections)
	if err != nil {
		return copyBatchPlan{}, err
	}
	allowed := make(map[copyBatchSelection]bool, len(normalized))
	for _, selection := range normalized {
		allowed[selection] = true
	}
	bySelection := make(map[copyBatchSelection]copyBatchResolution, len(resolutions))
	var stop error
	for _, resolution := range resolutions {
		selection := resolution.Selection
		selection.StoreID = strings.ToLower(selection.StoreID)
		if !allowed[selection] {
			return copyBatchPlan{}, errCopyBatchSelection
		}
		if _, exists := bySelection[selection]; exists {
			return copyBatchPlan{}, errCopyBatchSelection
		}
		if resolution.Merchant != "" && !sellerID.MatchString(resolution.Merchant) {
			return copyBatchPlan{}, ErrListingIdentity
		}
		switch resolution.State {
		case copyBatchResolved:
			if resolution.Identity == nil || resolution.Cause != nil || !validCopyBatchIdentity(owner, resolution.Merchant, *resolution.Identity) {
				return copyBatchPlan{}, ErrListingIdentity
			}
		case copyBatchMerchantUnresolved:
			if resolution.Merchant == "" || resolution.Identity != nil || resolution.Cause == nil {
				return copyBatchPlan{}, ErrListingIdentity
			}
		case copyBatchUnpartitioned, copyBatchRejected:
			if resolution.Merchant != "" || resolution.Identity != nil || resolution.Cause == nil {
				return copyBatchPlan{}, ErrListingIdentity
			}
		default:
			return copyBatchPlan{}, errCopyBatchSelection
		}
		switch {
		case !errors.Is(stop, ErrCopyBatchCapacityExceeded) && errors.Is(resolution.Cause, ErrCopyBatchCapacityExceeded):
			stop = resolution.Cause
		case stop == nil && isUnambiguousCopyBatchStepYield(resolution.Cause):
			stop = ErrCopyBatchCoordinatorStepYield
		}
		resolution.Selection = selection
		bySelection[selection] = resolution
	}
	// A cumulative limit takes precedence over a resumable step boundary.
	if stop != nil {
		return copyBatchPlan{}, stop
	}
	plan := copyBatchPlan{}
	groups := make([]copyBatchPlannedGroup, 0)
	identities := make([][]importIdentityCandidate, 0)
	index := make(map[ImportSourceKey]int)
	for _, selection := range normalized {
		resolution, exists := bySelection[selection]
		if !exists {
			resolution = copyBatchResolution{Selection: selection, State: copyBatchUnpartitioned}
		}
		if resolution.State == copyBatchRejected {
			plan.Rejected = append(plan.Rejected, resolution)
			continue
		}
		if resolution.State != copyBatchResolved {
			plan.Unresolved = append(plan.Unresolved, resolution)
			continue
		}
		identity := *resolution.Identity
		i, exists := index[identity.Key]
		if !exists {
			i = len(groups)
			index[identity.Key] = i
			groups = append(groups, copyBatchPlannedGroup{
				Key:            copyBatchGroupKey{Batch: strings.ToLower(batch), Source: identity.Key},
				Representative: selection,
			})
			identities = append(identities, nil)
		}
		groups[i].Selections = append(groups[i].Selections, selection)
		identities[i] = append(identities[i], identity)
	}
	// Same store cannot silently straddle merchant/market snapshots.
	// Normal token rotation between independently verified reads is not
	// a merchant conflict; the complete reader must still revalidate it.
	stores := map[string]copyBatchResolution{}
	partitionConflictMerchants := map[string]bool{}
	for _, selection := range normalized {
		r := bySelection[selection]
		if r.Merchant == "" {
			continue
		}
		if prior, ok := stores[selection.StoreID]; ok {
			if prior.Merchant != r.Merchant {
				// A merchant switch on one store can affect only the merchants
				// actually observed for that store. Do not poison unrelated
				// merchant partitions in the same Batch.
				partitionConflictMerchants[prior.Merchant] = true
				partitionConflictMerchants[r.Merchant] = true
			} else if prior.MarketsHash != r.MarketsHash {
				partitionConflictMerchants[r.Merchant] = true
			}
		} else {
			stores[selection.StoreID] = r
		}
	}
	for i := range groups {
		// A changed store partition is unknown until re-resolution. Fence
		// only the merchant partitions observed on that store; unresolved
		// rows with no merchant remain a separate global wildcard below.
		if partitionConflictMerchants[groups[i].Key.Source.Merchant] {
			blockCopyBatchGroup(&groups[i], "authorization_snapshot_changed")
		}
		for _, resolution := range plan.Unresolved {
			if copyBatchPossibleOverlap(groups[i].Key.Source, resolution) {
				blockCopyBatchGroup(&groups[i], "unresolved_overlap")
			}
		}
		for j := i; j < len(groups); j++ {
			if groups[i].Key.Source.Merchant != groups[j].Key.Source.Merchant {
				continue
			}
			for a, first := range identities[i] {
				for b, second := range identities[j] {
					if i == j && a >= b {
						continue
					}
					// Both projections were validated against this exact proof.
					// Only the row-specific root and migration anchors can differ.
					conflict := false
					if i == j && first.FamilyProof != nil && first.FamilyProof == second.FamilyProof {
						conflict = copyBatchUPRootConflict(first, second)
					} else {
						conflict = copyBatchIdentityConflict(first, second)
					}
					if conflict {
						blockCopyBatchGroup(&groups[i], "conflicting_identity")
						blockCopyBatchGroup(&groups[j], "conflicting_identity")
					}
				}
			}
		}
	}
	plan.Groups = groups
	return plan, nil
}

func blockCopyBatchGroup(group *copyBatchPlannedGroup, reason string) {
	group.Blocked = true
	if !slices.Contains(group.BlockReasons, reason) {
		group.BlockReasons = append(group.BlockReasons, reason)
	}
}

func validCopyBatchIdentity(owner, merchant string, candidate importIdentityCandidate) bool {
	key := candidate.Key
	if merchant == "" || key.Owner != owner || key.Merchant != merchant ||
		!strings.HasPrefix(candidate.Parent, "CBT") || !listingID.MatchString(candidate.Parent) {
		return false
	}
	if !validCopyBatchMappings(candidate) {
		return false
	}
	switch key.Model {
	case "legacy":
		if key.ID != candidate.Parent || candidate.Siteless != "" || candidate.MigratedFrom != "" ||
			len(candidate.Members) != 0 || len(candidate.Migration) != 0 || candidate.Variations == nil || len(candidate.Variations) > 100 {
			return false
		}
		return validIdentityIDs(candidate.Variations, sellerID.MatchString)
	case "up":
		if !sellerID.MatchString(key.ID) || candidate.Variations != nil || len(candidate.Members) == 0 || len(candidate.Members) > 100 ||
			!validIdentityIDs(candidate.Members, importUPID.MatchString) {
			return false
		}
		if candidate.MigratedFrom != "" {
			if candidate.MigratedFrom != candidate.Parent || candidate.Siteless != "" || len(candidate.Migration) < 2 || len(candidate.Migration) > 100 {
				return false
			}
			roots, ups := map[string]bool{}, map[string]bool{}
			for i, anchor := range candidate.Migration {
				if !sellerID.MatchString(anchor.Variation) || (i > 0 && candidate.Migration[i-1].Variation >= anchor.Variation) ||
					!strings.HasPrefix(anchor.Parent, "CBT") || !listingID.MatchString(anchor.Parent) || anchor.Parent == candidate.Parent ||
					!slices.Contains(candidate.Members, anchor.UP) || roots[anchor.Parent] || ups[anchor.UP] {
					return false
				}
				roots[anchor.Parent], ups[anchor.UP] = true, true
			}
			return true
		}
		return len(candidate.Migration) == 0 && slices.Contains(candidate.Members, candidate.Siteless)
	default:
		return false
	}
}

func validCopyBatchMappings(c importIdentityCandidate) bool {
	if c.FamilyProof != nil {
		proof := *c.FamilyProof
		if c.Key.Model != "up" || validateCopyBatchFamilyProof(proof) != nil ||
			proof.OwnerID != c.Key.Owner || proof.MerchantID != c.Key.Merchant || proof.FamilyID != c.Key.ID ||
			!slices.Equal(proof.MemberIDs, c.Members) || len(c.Mappings) != len(proof.Mappings) {
			return false
		}
		for i, familyMapping := range proof.Mappings {
			mapping := c.Mappings[i]
			if !mapping.Complete || mapping.UP != familyMapping.UPID ||
				!slices.Equal(mapping.Roots, familyMapping.Roots) || len(mapping.Aliases) != len(familyMapping.Aliases) {
				return false
			}
			for j, alias := range familyMapping.Aliases {
				projected := mapping.Aliases[j]
				if projected.Root != alias.Root || projected.Item != alias.ItemID ||
					projected.Site != alias.SiteID || projected.Logistic != alias.LogisticType {
					return false
				}
			}
		}
		if c.MigratedFrom == "" {
			return slices.ContainsFunc(proof.Mappings, func(mapping copyBatchFamilyMappingV1) bool {
				return mapping.UPID == c.Siteless && slices.Contains(mapping.Roots, c.Parent)
			})
		}
		for _, anchor := range c.Migration {
			if !slices.ContainsFunc(proof.Mappings, func(mapping copyBatchFamilyMappingV1) bool {
				return mapping.UPID == anchor.UP && slices.Contains(mapping.Roots, anchor.Parent)
			}) {
				return false
			}
		}
		return true
	}
	if len(c.Mappings) == 0 || len(c.Mappings) > 100 {
		return false
	}
	seenUP, seenRoot, seenAlias := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, m := range c.Mappings {
		if !m.Complete || seenUP[m.UP] || len(m.Roots) == 0 || len(m.Roots) > 500 ||
			!validIdentityIDs(m.Roots, func(id string) bool { return strings.HasPrefix(id, "CBT") && listingID.MatchString(id) }) ||
			len(m.Aliases) > 500 {
			return false
		}
		seenUP[m.UP] = true
		if c.Key.Model == "legacy" {
			if m.UP != "" || len(m.Roots) != 1 || m.Roots[0] != c.Parent {
				return false
			}
		} else if !slices.Contains(c.Members, m.UP) {
			return false
		}
		for _, root := range m.Roots {
			if seenRoot[root] {
				return false
			}
			seenRoot[root] = true
		}
		for i, alias := range m.Aliases {
			if (i > 0 && compareIdentityAlias(m.Aliases[i-1], alias) >= 0) || !slices.Contains(m.Roots, alias.Root) || !listingID.MatchString(alias.Item) || len(alias.Site) != 3 ||
				alias.Site == "CBT" || !strings.HasPrefix(alias.Item, alias.Site) || seenAlias[alias.Item] {
				return false
			}
			seenAlias[alias.Item] = true
		}
	}
	if c.MigratedFrom != "" {
		if len(c.Mappings) != len(c.Members) {
			return false
		}
		for _, anchor := range c.Migration {
			if !slices.ContainsFunc(c.Mappings, func(m importIdentityMapping) bool {
				return m.UP == anchor.UP && slices.Contains(m.Roots, anchor.Parent)
			}) {
				return false
			}
		}
		return true
	}
	return len(c.Mappings) == 1 && c.Mappings[0].UP == c.Siteless && slices.Contains(c.Mappings[0].Roots, c.Parent)
}

func validIdentityIDs(ids []string, valid func(string) bool) bool {
	for i, id := range ids {
		if !valid(id) || (i > 0 && ids[i-1] >= id) {
			return false
		}
	}
	return true
}

// D3.2 deliberately has no finite proof producer or release switch.
func copyBatchPossibleOverlap(key ImportSourceKey, unresolved copyBatchResolution) bool {
	return unresolved.Merchant == "" || unresolved.Merchant == key.Merchant
}

func copyBatchMappingConflict(a, b importIdentityCandidate) bool {
	if a.Key == b.Key && (a.FamilyProof != nil || b.FamilyProof != nil) {
		if a.FamilyProof == nil || b.FamilyProof == nil ||
			!copyBatchFamilyProofSemanticEqual(*a.FamilyProof, *b.FamilyProof) {
			return true
		}
	}
	for _, x := range a.Mappings {
		for _, y := range b.Mappings {
			if x.UP == y.UP && (x.UP != "" || a.Key == b.Key) && x.Complete && y.Complete {
				if !slices.Equal(x.Roots, y.Roots) || len(x.Aliases) != len(y.Aliases) {
					return true
				}
				for i, left := range x.Aliases {
					right := y.Aliases[i]
					if left.Root != right.Root || left.Item != right.Item || left.Site != right.Site ||
						(left.Logistic != "" && right.Logistic != "" && left.Logistic != right.Logistic) {
						return true
					}
				}
			}
			for _, root := range x.Roots {
				if x.UP != y.UP && slices.Contains(y.Roots, root) {
					return true
				}
			}
			aliases := make(map[string]importIdentityAlias, len(y.Aliases))
			for _, right := range y.Aliases {
				aliases[right.Item] = right
			}
			for _, left := range x.Aliases {
				if right, ok := aliases[left.Item]; ok && (left.Root != right.Root || x.UP != y.UP ||
					left.Site != right.Site || (left.Logistic != "" && right.Logistic != "" && left.Logistic != right.Logistic)) {
					return true
				}
			}
		}
	}
	return false
}

func copyBatchIdentityConflict(a, b importIdentityCandidate) bool {
	if copyBatchMappingConflict(a, b) {
		return true
	}
	if a.Key == b.Key {
		if a.Key.Model == "legacy" {
			return !slices.Equal(a.Variations, b.Variations)
		}
		// The same Family with different membership is not a duplicate.
		// Two different selected UPs cannot claim one parent.
		return !slices.Equal(a.Members, b.Members) || copyBatchUPRootConflict(a, b)
	}
	// Cross-model relations are forward-only. In the absence of a
	// proven disjoint relation, fail closed for this merchant until a
	// later revalidation protocol can safely release the mixed groups.
	if a.Key.Model != b.Key.Model {
		return true
	}
	if a.Parent == b.Parent {
		return true
	}
	if a.Key.Model == "up" {
		return copyBatchUPRootConflict(a, b) ||
			slices.ContainsFunc(a.Members, func(id string) bool { return slices.Contains(b.Members, id) })
	}
	return false
}

func copyBatchUPRootConflict(a, b importIdentityCandidate) bool {
	if a.Parent == b.Parent {
		if a.MigratedFrom != b.MigratedFrom {
			return true
		}
		if a.MigratedFrom != "" && !slices.Equal(a.Migration, b.Migration) {
			return true
		}
	}
	rootUP := func(candidate importIdentityCandidate) map[string]string {
		if candidate.MigratedFrom == "" {
			return map[string]string{candidate.Parent: candidate.Siteless}
		}
		out := make(map[string]string, len(candidate.Migration))
		for _, anchor := range candidate.Migration {
			out[anchor.Parent] = anchor.UP
		}
		return out
	}
	ar, br := rootUP(a), rootUP(b)
	if a.MigratedFrom != "" && br[a.MigratedFrom] != "" || b.MigratedFrom != "" && ar[b.MigratedFrom] != "" {
		return true
	}
	for root, up := range ar {
		if other, exists := br[root]; exists && up != other {
			return true
		}
	}
	return false
}
