package meli

import (
	"slices"
	"strings"
	"time"
)

// Only internal, authorization-bound resolver results may enter this pure
// planner. No HTTP API accepts these fields. Merchant == "" is unpartitioned.
type copyBatchResolution struct {
	Selection   copyBatchSelection
	Merchant    string
	Identity    *importIdentityCandidate
	ObservedAt  time.Time
	AccessHash  [32]byte
	MarketsHash [32]byte
	// Non-nil only for an authoritative, complete finite overlap proof.
	// The first reader never constructs it from partial hints.
	Overlap *copyBatchFiniteOverlap
}

type copyBatchFiniteOverlap struct {
	keys []ImportSourceKey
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

// This is a preliminary read plan, not a claim/commit authorization. Even
// unblocked groups need complete source reads and fresh anchor validation.
func planCopyBatch(owner, batch string, selections []copyBatchSelection, resolutions []copyBatchResolution) ([]copyBatchPlannedGroup, error) {
	if !validUUID(owner) || !validUUID(batch) {
		return nil, errCopyBatchSelection
	}
	normalized, _, err := normalizeCopyBatchSelections(selections)
	if err != nil {
		return nil, err
	}
	allowed := make(map[copyBatchSelection]bool, len(normalized))
	for _, selection := range normalized {
		allowed[selection] = true
	}
	bySelection := make(map[copyBatchSelection]copyBatchResolution, len(resolutions))
	for _, resolution := range resolutions {
		selection := resolution.Selection
		selection.StoreID = strings.ToLower(selection.StoreID)
		if !allowed[selection] {
			return nil, errCopyBatchSelection
		}
		if _, exists := bySelection[selection]; exists {
			return nil, errCopyBatchSelection
		}
		if resolution.Merchant != "" && !sellerID.MatchString(resolution.Merchant) {
			return nil, ErrListingIdentity
		}
		if resolution.Identity != nil {
			if !validCopyBatchIdentity(owner, resolution.Merchant, *resolution.Identity) {
				return nil, ErrListingIdentity
			}
		}
		bySelection[selection] = resolution
	}
	groups := make([]copyBatchPlannedGroup, 0)
	identities := make([][]importIdentityCandidate, 0)
	index := make(map[ImportSourceKey]int)
	unresolved := make([]copyBatchResolution, 0)
	for _, selection := range normalized {
		resolution := bySelection[selection]
		if resolution.Identity == nil {
			unresolved = append(unresolved, resolution)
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
	for i := range groups {
		for _, resolution := range unresolved {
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
					if copyBatchIdentityConflict(first, second) {
						blockCopyBatchGroup(&groups[i], "conflicting_identity")
						blockCopyBatchGroup(&groups[j], "conflicting_identity")
					}
				}
			}
		}
	}
	return groups, nil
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

func validIdentityIDs(ids []string, valid func(string) bool) bool {
	for i, id := range ids {
		if !valid(id) || (i > 0 && ids[i-1] >= id) {
			return false
		}
	}
	return true
}

// A nil, malformed or unpartitioned scope cannot prove non-overlap. Only
// validated internal complete proofs may restrict a merchant-wide barrier.
func copyBatchPossibleOverlap(key ImportSourceKey, unresolved copyBatchResolution) bool {
	if unresolved.Merchant == "" {
		return true
	}
	if unresolved.Merchant != key.Merchant {
		return false
	}
	if unresolved.Overlap == nil || len(unresolved.Overlap.keys) == 0 || len(unresolved.Overlap.keys) > maxCopyBatchSelections {
		return true
	}
	for _, possible := range unresolved.Overlap.keys {
		if possible.Owner != key.Owner || possible.Merchant != unresolved.Merchant ||
			!(possible.Model == "legacy" && strings.HasPrefix(possible.ID, "CBT") && listingID.MatchString(possible.ID) ||
				possible.Model == "up" && sellerID.MatchString(possible.ID)) {
			return true
		}
	}
	return slices.Contains(unresolved.Overlap.keys, key)
}

func copyBatchIdentityConflict(a, b importIdentityCandidate) bool {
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
