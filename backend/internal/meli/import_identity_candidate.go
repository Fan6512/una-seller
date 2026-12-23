package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

// isCopyBatchCoordinatorStepYield accepts only an unambiguous step deadline.
// Joined errors retain their non-deadline cause; in particular an unconfirmed
// durable GET reservation must never be downgraded to a resumable yield.
func isCopyBatchCoordinatorStepYield(err error, ctx context.Context) bool {
	if isUnambiguousCopyBatchStepYield(err) {
		return true
	}
	if err == nil || errors.Is(err, errCopyBatchGETReservationUnknown) ||
		errors.Is(err, errCopyBatchCoordinatorLeaseLost) || isJoinedCopyBatchError(err) {
		return false
	}
	return errors.Is(context.Cause(ctx), ErrCopyBatchCoordinatorStepYield) &&
		errors.Is(err, context.DeadlineExceeded)
}

// A candidate is selected-source evidence, not permission to write or a
// complete Family snapshot. Only the complete reader may produce product
// material. Provider identities stay outside OwnProduct.
type importIdentityCandidate struct {
	Key          ImportSourceKey
	Parent       string
	Siteless     string
	Members      []string
	Variations   []string
	MigratedFrom string
	Migration    []importMigrationAnchor
	Mappings     []importIdentityMapping
	FamilyProof  *copyBatchFamilyProofV1
}

type importMigrationAnchor struct {
	Variation string
	Parent    string
	UP        string
}

// Complete means the root/alias set for this UP (or Legacy parent)
// was observed; it does not claim every Family member was read.
type importIdentityMapping struct {
	UP       string
	Roots    []string
	Aliases  []importIdentityAlias
	Complete bool
}

type importIdentityAlias struct {
	Root, Item, Site, Logistic string
}

func compareIdentityAlias(a, b importIdentityAlias) int {
	for _, pair := range [][2]string{{a.Root, b.Root}, {a.Item, b.Item}, {a.Site, b.Site}, {a.Logistic, b.Logistic}} {
		if c := strings.Compare(pair[0], pair[1]); c != 0 {
			return c
		}
	}
	return 0
}

func sortIdentityMapping(m *importIdentityMapping) {
	slices.Sort(m.Roots)
	slices.SortFunc(m.Aliases, compareIdentityAlias)
}

func appendIdentityAliases(m *importIdentityMapping, root string, links []importLink) error {
	for _, link := range links {
		if !listingID.MatchString(link.Item) || len(link.Site) != 3 || link.Site == "CBT" || !strings.HasPrefix(link.Item, link.Site) ||
			slices.ContainsFunc(m.Aliases, func(a importIdentityAlias) bool { return a.Item == link.Item }) || len(m.Aliases) >= 500 {
			return ErrImportSourceIncomplete
		}
		m.Aliases = append(m.Aliases, importIdentityAlias{root, link.Item, link.Site, link.Logistic})
	}
	return nil
}

func readImportIdentityCandidate(owner, merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter) (importIdentityCandidate, error) {
	return readImportIdentityCandidateMode(owner, merchant, markets, scope, child, selected, get, nil, nil)
}

func readImportIdentityCandidateWithFamilyProof(owner, merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter, progress *copyBatchFamilyProgress) (importIdentityCandidate, error) {
	if progress == nil {
		return importIdentityCandidate{}, ErrImportSourceIncomplete
	}
	return readImportIdentityCandidateMode(owner, merchant, markets, scope, child, selected, get, progress, nil)
}

func readImportIdentityCandidateMode(owner, merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter, progress *copyBatchFamilyProgress, probe *copyBatchProbe) (importIdentityCandidate, error) {
	a, err := readImportSelectionAnchors(merchant, markets, scope, child, selected, get)
	if err != nil {
		return importIdentityCandidate{}, err
	}
	if progress != nil && progress.Prefix != nil && (progress.SelectedUP != a.siteless || progress.Parent != a.parentID || (a.siteless == "" && probe == nil)) {
		return importIdentityCandidate{}, ErrListingIdentity
	}
	if a.siteless == "" {
		if probe != nil {
			probe.parent = a.parentID
		}
		migration, err := readImportMigration(a.parent, get)
		if err != nil {
			return importIdentityCandidate{}, err
		}
		if migration != nil {
			if probe != nil {
				probe.migration = migration
				return probe.migrated(owner, a, get)
			}
			// Conservative exception: reuse the proven complete migration
			// reader until the D3.3 cost/equivalence experiment can replace
			// it. Never infer the Family from just one migrated variant.
			source, err := resolveMigratedImport(owner, merchant, markets, scope, *migration, get)
			if err != nil {
				return importIdentityCandidate{}, err
			}
			members := make([]string, 0, len(source.Variants))
			mappingEvidence := make([]importIdentityMapping, 0, len(source.Variants))
			for _, variant := range source.Variants {
				members = append(members, variant.UP.ID)
				evidence := importIdentityMapping{UP: variant.UP.ID, Complete: true}
				for _, parent := range variant.Parents {
					evidence.Roots = append(evidence.Roots, parent.ID)
				}
				for _, alias := range variant.Aliases {
					root, err := importParent(alias.Item)
					if err != nil {
						return importIdentityCandidate{}, err
					}
					evidence.Aliases = append(evidence.Aliases, importIdentityAlias{root, alias.Item.ID, alias.Item.Site, alias.Item.Logistic})
				}
				sortIdentityMapping(&evidence)
				mappingEvidence = append(mappingEvidence, evidence)
			}
			slices.SortFunc(mappingEvidence, func(a, b importIdentityMapping) int { return strings.Compare(a.UP, b.UP) })
			slices.Sort(members)
			anchors := make([]importMigrationAnchor, 0, len(migration.Variants))
			for _, variant := range migration.Variants {
				anchors = append(anchors, importMigrationAnchor{Variation: variant.Variation.String(), Parent: variant.Parent, UP: variant.UP})
			}
			var familyProof *copyBatchFamilyProofV1
			if progress != nil {
				proof, err := copyBatchFamilyProofFromImportSource(owner, merchant, source, time.Now())
				if err != nil {
					return importIdentityCandidate{}, err
				}
				familyProof = &proof
				mappingEvidence = copyBatchFamilyProofIdentityMappings(proof)
			}
			return importIdentityCandidate{
				Key: source.Key, Parent: a.parentID, Members: members, MigratedFrom: a.parentID,
				Migration: anchors, Mappings: mappingEvidence, FamilyProof: familyProof,
			}, nil
		}
		var rows []struct {
			ID json.Number `json:"id"`
		}
		if json.Unmarshal(a.parent.Variations, &rows) != nil || rows == nil || len(rows) > 100 {
			return importIdentityCandidate{}, ErrImportSourceIncomplete
		}
		variations := make([]string, 0, len(rows))
		for _, row := range rows {
			if !sellerID.MatchString(row.ID.String()) {
				return importIdentityCandidate{}, ErrImportSourceIncomplete
			}
			variations = append(variations, row.ID.String())
		}
		slices.Sort(variations)
		for i := 1; i < len(variations); i++ {
			if variations[i] == variations[i-1] {
				return importIdentityCandidate{}, ErrImportSourceIncomplete
			}
		}
		var mapping struct {
			Item    string       `json:"item_id"`
			Markets []importLink `json:"marketplace_items"`
		}
		if err := get("/items/"+a.parentID+"/marketplace_items", &mapping); err != nil {
			return importIdentityCandidate{}, err
		}
		if mapping.Item != a.parentID || len(mapping.Markets) == 0 {
			return importIdentityCandidate{}, ErrImportSourceIncomplete
		}
		if err := verifyImportAliasCoverage(a.parent.Markets, mapping.Markets, markets); err != nil {
			return importIdentityCandidate{}, err
		}
		if err := verifyIdentitySelectedLink(a, mapping.Markets, merchant, selected, false); err != nil {
			return importIdentityCandidate{}, err
		}
		evidence := importIdentityMapping{Roots: []string{a.parentID}, Complete: true}
		if err := appendIdentityAliases(&evidence, a.parentID, mapping.Markets); err != nil {
			return importIdentityCandidate{}, err
		}
		sortIdentityMapping(&evidence)
		if probe != nil {
			probe.links = mapping.Markets
		}
		return importIdentityCandidate{
			Key: ImportSourceKey{owner, merchant, "legacy", a.parentID}, Parent: a.parentID, Variations: variations, Mappings: []importIdentityMapping{evidence},
		}, nil
	}
	f, err := readImportFamilyAnchor(merchant, a.item, a.parent, a.siteless, get)
	if err != nil {
		return importIdentityCandidate{}, err
	}
	familyID := f.first.Family.String()
	var mappings []importUPMapping
	var cached *copyBatchFamilyProofV1
	if probe != nil {
		cached = probe.work.Proofs[merchant+"/"+familyID]
	}
	if cached != nil {
		mappings = copyBatchProofMappings(*cached)[a.siteless]
	} else if err := get("/marketplace/user-products/"+a.siteless+"/mapping", &mappings); err != nil {
		return importIdentityCandidate{}, err
	}
	if len(mappings) == 0 || len(mappings) > 500 {
		return importIdentityCandidate{}, ErrImportSourceIncomplete
	}
	roots := make(map[string]bool, len(mappings))
	evidence := importIdentityMapping{UP: a.siteless, Complete: true}
	found := false
	for _, mapping := range mappings {
		if err := verifyImportUPMapping(mapping, merchant, a.siteless); err != nil {
			return importIdentityCandidate{}, err
		}
		if roots[mapping.Item] {
			return importIdentityCandidate{}, ErrListingIdentity
		}
		roots[mapping.Item] = true
		evidence.Roots = append(evidence.Roots, mapping.Item)
		if err := appendIdentityAliases(&evidence, mapping.Item, mapping.Links); err != nil {
			return importIdentityCandidate{}, err
		}
		if mapping.Item != a.parentID {
			if slices.ContainsFunc(mapping.Links, func(link importLink) bool { return link.Item == selected }) {
				return importIdentityCandidate{}, ErrListingIdentity
			}
			continue
		}
		if (a.parent.Siteless != "" && a.parent.Siteless != a.siteless) ||
			(a.parent.UP != "" && a.parent.UP != expectedCBTParentUPID(a.siteless)) ||
			(a.parent.Family != "" && a.parent.Family.String() != familyID) {
			return importIdentityCandidate{}, ErrListingIdentity
		}
		if err := verifyImportAliasCoverage(a.parent.Markets, mapping.Links, markets); err != nil {
			return importIdentityCandidate{}, err
		}
		if err := verifyIdentitySelectedLink(a, mapping.Links, merchant, selected, true); err != nil {
			return importIdentityCandidate{}, err
		}
		found = true
	}
	if !found {
		return importIdentityCandidate{}, ErrImportSourceIncomplete
	}
	if err := verifyImportAliasSiteUP(a.item, child, get); err != nil {
		return importIdentityCandidate{}, err
	}
	sortIdentityMapping(&evidence)
	candidateMappings := []importIdentityMapping{evidence}
	var familyProof *copyBatchFamilyProofV1
	if cached != nil {
		familyProof = cached
		candidateMappings = copyBatchFamilyProofIdentityMappings(*cached)
	} else if progress != nil {
		progress.SelectedUP, progress.Parent = a.siteless, a.parentID
		proof, err := progress.readCopyBatchFamilyMappingProof(owner, merchant, familyID, f.family.Members, get,
			map[string][]importUPMapping{a.siteless: mappings}, time.Now())
		if err != nil {
			return importIdentityCandidate{}, err
		}
		familyProof = &proof
		candidateMappings = copyBatchFamilyProofIdentityMappings(proof)
	}
	return importIdentityCandidate{
		Key: ImportSourceKey{owner, merchant, "up", familyID}, Parent: a.parentID, Siteless: a.siteless,
		Members: f.family.Members, Mappings: candidateMappings, FamilyProof: familyProof,
	}, nil
}

func verifyIdentitySelectedLink(a importSelectionAnchors, links []importLink, merchant, selected string, up bool) error {
	seen := make(map[string]bool, len(links))
	found := false
	for _, link := range links {
		if !listingID.MatchString(link.Item) || link.Site == "CBT" || len(link.Site) != 3 ||
			!strings.HasPrefix(link.Item, link.Site) || seen[link.Item] {
			return ErrImportSourceIncomplete
		}
		seen[link.Item] = true
		if link.Item != selected {
			continue
		}
		if up && link.Logistic == "" {
			return ErrImportSourceIncomplete
		}
		if err := verifyImportAliasIdentity(a.item, link, a.parentID, merchant, a.siteless, a.parent.Markets, a.marketSeller); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return ErrImportSourceIncomplete
	}
	return nil
}

// Expected business failures are explicit outcomes, never a partially
// populated result paired with a non-nil error. Hard input errors return no
// result; the caller must not plan on an incomplete set after such an error.
func (s *Service) readCopyBatchIdentity(ctx context.Context, owner string, selection copyBatchSelection) (copyBatchResolution, error) {
	return s.readCopyBatchIdentityMode(ctx, owner, selection, nil, nil, nil)
}

func (s *Service) readCopyBatchIdentityWithFamilyProof(ctx context.Context, owner string, selection copyBatchSelection, progress *copyBatchFamilyProgress, wrap func(importGetter) importGetter) (copyBatchResolution, error) {
	if progress == nil {
		return copyBatchResolution{}, ErrImportSourceIncomplete
	}
	previous := *progress
	result, err := s.readCopyBatchIdentityMode(ctx, owner, selection, progress, wrap, nil)
	if errors.Is(result.Cause, errCopyBatchGETReservationUnknown) {
		// No provider GET may follow an unconfirmed reservation. Restore the
		// last durable prefix rather than discarding already verified members.
		*progress = previous
	} else if !errors.Is(result.Cause, ErrCopyBatchCoordinatorStepYield) {
		*progress = copyBatchFamilyProgress{}
	} else if progress.Prefix == nil {
		// The final authorization lookup can hit the step deadline after
		// the reader consumed the previous prefix. Never lose that cursor.
		*progress = previous
	}
	return result, err
}

// Only explicit scope/policy outcomes from listingScope prove that the prior
// authorization is no longer valid. PostgreSQL, decode and context failures
// cannot be converted into an authorization observation.
func copyBatchScopeAuthorizationError(err error) bool {
	return errors.Is(err, ErrStoreNotFound) || errors.Is(err, ErrSiteNotAuthorized) ||
		errors.Is(err, ErrReauthorizationRequired) || errors.Is(err, ErrRefreshUnknown)
}

func copyBatchIdentityFromFamilyProof(owner, merchant, child string, selection copyBatchSelection, proofs map[string]*copyBatchFamilyProofV1) (importIdentityCandidate, bool, error) {
	var selected copyBatchFamilyAliasV1
	var member string
	var selectedProof *copyBatchFamilyProofV1
	found := false
	for key, proof := range proofs {
		if !strings.HasPrefix(key, merchant+"/") {
			continue
		}
		if proof == nil || proof.OwnerID != owner || proof.MerchantID != merchant ||
			key != merchant+"/"+proof.FamilyID || validateCopyBatchFamilyProof(*proof) != nil {
			return importIdentityCandidate{}, false, ErrListingIdentity
		}
		for _, mapping := range proof.Mappings {
			for _, alias := range mapping.Aliases {
				if alias.ItemID != selection.ItemID {
					continue
				}
				if alias.SiteID != selection.Site || alias.LogisticType != selection.Logistic || found {
					return importIdentityCandidate{}, true, ErrListingIdentity
				}
				selected, member, selectedProof, found = alias, mapping.UPID, proof, true
			}
		}
	}
	if !found {
		return importIdentityCandidate{}, false, nil
	}
	if (selected.UserID != nil && *selected.UserID != child) ||
		(selected.SellerID != nil && *selected.SellerID != child) {
		return importIdentityCandidate{}, true, ErrListingIdentity
	}
	candidate := importIdentityCandidate{
		Key:         ImportSourceKey{owner, merchant, "up", selectedProof.FamilyID},
		Parent:      selected.Root,
		Siteless:    member,
		Members:     slices.Clone(selectedProof.MemberIDs),
		Mappings:    copyBatchFamilyProofIdentityMappings(*selectedProof),
		FamilyProof: selectedProof,
	}
	if !validCopyBatchIdentity(owner, merchant, candidate) {
		return importIdentityCandidate{}, true, ErrListingIdentity
	}
	return candidate, true, nil
}

func (s *Service) readCopyBatchIdentityMode(ctx context.Context, owner string, selection copyBatchSelection, progress *copyBatchFamilyProgress, wrap func(importGetter) importGetter, probe *copyBatchProbe) (copyBatchResolution, error) {
	normalized, _, err := normalizeCopyBatchSelections([]copyBatchSelection{selection})
	if err != nil || !validUUID(owner) {
		return copyBatchResolution{}, errCopyBatchSelection
	}
	selection = normalized[0]
	result := copyBatchResolution{Selection: selection, State: copyBatchUnpartitioned}
	var timeoutCause error
	if progress != nil {
		timeoutCause = ErrCopyBatchCoordinatorStepYield
	}
	ctx, cancel := context.WithTimeoutCause(ctx, copyBatchCoordinatorStepTimeout, timeoutCause)
	defer cancel()
	scope := ListingScope{Site: selection.Site, Logistic: selection.Logistic}
	row, child, err := s.listingScope(ctx, owner, selection.StoreID, scope)
	if err != nil {
		if isCopyBatchCoordinatorStepYield(err, ctx) {
			result.Cause = ErrCopyBatchCoordinatorStepYield
			return result, nil
		}
		if !copyBatchScopeAuthorizationError(err) {
			if ctxErr := ctx.Err(); ctxErr != nil {
				result.Cause = ctxErr
				return result, nil
			}
			return copyBatchResolution{}, fmt.Errorf("read copy batch authorization: %w", err)
		}
		if errors.Is(err, ErrStoreNotFound) || (errors.Is(err, ErrSiteNotAuthorized) && row.marketsStatus == "verified") {
			result.State = copyBatchRejected
		}
		result.Cause = err
		return result, nil
	}
	if row.operationsPaused {
		result.Cause = ErrStoreOperationsPaused
		return result, nil
	}
	if row.marketsStatus != "verified" || !sellerID.MatchString(row.sellerID) || !sellerID.MatchString(child) {
		result.Cause = ErrSiteNotAuthorized
		return result, nil
	}
	result.Merchant = row.sellerID
	result.State = copyBatchMerchantUnresolved
	result.ObservedAt = time.Now()
	result.AccessHash = sha256.Sum256(row.accessCipher)
	result.MarketsHash = sha256.Sum256(row.marketsJSON)
	if progress != nil {
		if progress.Prefix != nil && (progress.Selection != selection || progress.AccessHash != result.AccessHash || progress.MarketsHash != result.MarketsHash) {
			return copyBatchResolution{Selection: selection, State: copyBatchUnpartitioned, Cause: ErrListingAuthorizationChanged}, nil
		}
		progress.Selection, progress.AccessHash, progress.MarketsHash = selection, result.AccessHash, result.MarketsHash
	}
	if row.expires == nil || !row.expires.After(time.Now().Add(importSegmentMinTokenLifetime)) {
		result.Cause = ErrListingTokenExpired
		return result, nil
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		// The scope lookup already verified the connected state. A local
		// decryption/decoding failure is not new authorization evidence.
		if errors.Is(err, ErrRefreshUnknown) {
			return copyBatchResolution{}, fmt.Errorf("load copy batch authorization snapshot: %w", err)
		}
		result.Cause = err
		return result, nil
	}
	get := s.importSourceGetter(ctx, auth.AccessToken)
	if probe != nil {
		if probe.merchant != row.sellerID {
			return copyBatchResolution{Selection: selection, State: copyBatchUnpartitioned, Cause: ErrListingAuthorizationChanged}, nil
		}
		probe.child = child
		// A complete Family proof already contains the selected alias and its
		// parent/UP coordinates. Reuse it for subsequent selections in this
		// Family; the Child still performs a full fresh source read and final
		// proof comparison before any product write.
		if (progress == nil || progress.Prefix == nil) && probe.work != nil {
			candidate, found, proofErr := copyBatchIdentityFromFamilyProof(owner, row.sellerID, child, selection, probe.work.Proofs)
			if proofErr != nil {
				result.Cause = proofErr
				return result, nil
			}
			if found {
				current, seller, recheckErr := s.listingScope(ctx, owner, selection.StoreID, scope)
				if isCopyBatchCoordinatorStepYield(recheckErr, ctx) {
					result.Cause = ErrCopyBatchCoordinatorStepYield
					return result, nil
				}
				if recheckErr != nil && !copyBatchScopeAuthorizationError(recheckErr) {
					if ctxErr := ctx.Err(); ctxErr != nil {
						result.Cause = ctxErr
						return result, nil
					}
					return copyBatchResolution{}, fmt.Errorf("recheck copy batch authorization: %w", recheckErr)
				}
				if recheckErr != nil || seller != child || current.sellerID != row.sellerID ||
					current.marketsStatus != row.marketsStatus || !bytes.Equal(current.marketsJSON, row.marketsJSON) ||
					!bytes.Equal(current.accessCipher, row.accessCipher) || current.expires == nil ||
					!current.expires.After(time.Now()) || !current.expires.Equal(*row.expires) {
					return copyBatchResolution{Selection: selection, State: copyBatchUnpartitioned, Cause: ErrListingAuthorizationChanged}, nil
				}
				result.ObservedAt = time.Now()
				result.State = copyBatchResolved
				result.Identity = &candidate
				return result, nil
			}
		}
		if copyWorkerEpochFromContext(ctx) != nil {
			ctx = withCopyWorkerSendBinding(ctx, &copyWorkerSendBinding{
				reserve: func(sendCtx context.Context) (copycontrol.SendAttempt, error) {
					return s.reserveCopyWorkerCoordinatorSend(sendCtx, probe.budget.task, selection, row)
				},
				budget: probe.budget,
				lease:  probe.budget.task.Lease,
			})
		}
		get = probe.getter(retryIncompleteImportItem(probe.budget.wrap(ctx, s.importSourceGetterWithRetry(ctx, auth.AccessToken, &probe.retryUntil))))
	}
	if wrap != nil {
		get = wrap(get)
	}
	var candidate importIdentityCandidate
	var readErr error
	if progress != nil {
		read := get
		get = func(path string, target any) error {
			err := read(path, target)
			if isCopyBatchCoordinatorStepYield(err, ctx) {
				return ErrCopyBatchCoordinatorStepYield
			}
			return err
		}
		candidate, readErr = readImportIdentityCandidateMode(owner, row.sellerID, auth.Markets, scope, child, selection.ItemID, get, progress, probe)
	} else {
		candidate, readErr = readImportIdentityCandidate(owner, row.sellerID, auth.Markets, scope, child, selection.ItemID, get)
	}
	if isCopyBatchCoordinatorStepYield(readErr, ctx) {
		result.Cause = ErrCopyBatchCoordinatorStepYield
		return result, nil
	}
	// An unconfirmed durable reservation is already the authoritative read
	// outcome. Do not issue a second query on its expired context or risk
	// obscuring whether the GET budget was charged.
	var joinedReadError interface{ Unwrap() []error }
	if errors.Is(readErr, ErrStoreOperationsPaused) || errors.Is(readErr, errCopyBatchGETReservationUnknown) ||
		errors.Is(readErr, errCopyBatchCoordinatorLeaseLost) || errors.Is(readErr, context.Canceled) ||
		errors.As(readErr, &joinedReadError) {
		result.Cause = readErr
		return result, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		if isCopyBatchCoordinatorStepYield(ctxErr, ctx) {
			result.Cause = ErrCopyBatchCoordinatorStepYield
		} else {
			result.Cause = ctxErr
		}
		return result, nil
	}
	current, seller, err := s.listingScope(ctx, owner, selection.StoreID, scope)
	if isCopyBatchCoordinatorStepYield(err, ctx) {
		result.Cause = ErrCopyBatchCoordinatorStepYield
		return result, nil
	}
	if err != nil && !copyBatchScopeAuthorizationError(err) {
		// This step cannot seal a merchant or persist its provider outcome
		// without a successful authorization recheck.
		if ctxErr := ctx.Err(); ctxErr != nil {
			result.Cause = ctxErr
			return result, nil
		}
		return copyBatchResolution{}, fmt.Errorf("recheck copy batch authorization: %w", err)
	}
	if err != nil || seller != child || current.sellerID != row.sellerID || current.marketsStatus != row.marketsStatus ||
		!bytes.Equal(current.marketsJSON, row.marketsJSON) || !bytes.Equal(current.accessCipher, row.accessCipher) ||
		current.expires == nil || !current.expires.After(time.Now()) || !current.expires.Equal(*row.expires) {
		return copyBatchResolution{Selection: selection, State: copyBatchUnpartitioned, Cause: ErrListingAuthorizationChanged}, nil
	}
	if readErr != nil {
		result.Cause = readErr
		return result, nil
	}
	result.ObservedAt = time.Now()
	result.State = copyBatchResolved
	result.Identity = &candidate
	return result, nil
}
