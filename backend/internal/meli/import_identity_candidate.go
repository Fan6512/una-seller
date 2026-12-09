package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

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
}

type importMigrationAnchor struct {
	Variation string
	Parent    string
	UP        string
}

func readImportIdentityCandidate(owner, merchant string, markets []Marketplace, scope ListingScope, child, selected string, get importGetter) (importIdentityCandidate, error) {
	a, err := readImportSelectionAnchors(merchant, markets, scope, child, selected, get)
	if err != nil {
		return importIdentityCandidate{}, err
	}
	if a.siteless == "" {
		migration, err := readImportMigration(a.parent, get)
		if err != nil {
			return importIdentityCandidate{}, err
		}
		if migration != nil {
			// Conservative exception: reuse the proven complete migration
			// reader until the D3.3 cost/equivalence experiment can replace
			// it. Never infer the Family from just one migrated variant.
			source, err := resolveMigratedImport(owner, merchant, markets, scope, *migration, get)
			if err != nil {
				return importIdentityCandidate{}, err
			}
			members := make([]string, 0, len(source.Variants))
			for _, variant := range source.Variants {
				members = append(members, variant.UP.ID)
			}
			slices.Sort(members)
			anchors := make([]importMigrationAnchor, 0, len(migration.Variants))
			for _, variant := range migration.Variants {
				anchors = append(anchors, importMigrationAnchor{Variation: variant.Variation.String(), Parent: variant.Parent, UP: variant.UP})
			}
			return importIdentityCandidate{
				Key: source.Key, Parent: a.parentID, Members: members, MigratedFrom: a.parentID, Migration: anchors,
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
		return importIdentityCandidate{
			Key: ImportSourceKey{owner, merchant, "legacy", a.parentID}, Parent: a.parentID, Variations: variations,
		}, nil
	}
	f, err := readImportFamilyAnchor(merchant, a.item, a.parent, a.siteless, get)
	if err != nil {
		return importIdentityCandidate{}, err
	}
	familyID := f.first.Family.String()
	var mappings []importUPMapping
	if err := get("/marketplace/user-products/"+a.siteless+"/mapping", &mappings); err != nil {
		return importIdentityCandidate{}, err
	}
	if len(mappings) == 0 || len(mappings) > 500 {
		return importIdentityCandidate{}, ErrImportSourceIncomplete
	}
	roots := make(map[string]bool, len(mappings))
	found := false
	for _, mapping := range mappings {
		if err := verifyImportUPMapping(mapping, merchant, a.siteless); err != nil {
			return importIdentityCandidate{}, err
		}
		if roots[mapping.Item] {
			return importIdentityCandidate{}, ErrListingIdentity
		}
		roots[mapping.Item] = true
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
	return importIdentityCandidate{
		Key: ImportSourceKey{owner, merchant, "up", familyID}, Parent: a.parentID, Siteless: a.siteless, Members: f.family.Members,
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

// This read-only entry point binds the candidate and the merchant partition
// to current authorization. On unknown authorization it returns no merchant,
// forcing the planner to use a batch-wide barrier. No callers may pass client
// supplied identities or reuse this result as a final write authorization.
func (s *Service) readCopyBatchIdentity(ctx context.Context, owner string, selection copyBatchSelection) (copyBatchResolution, error) {
	result := copyBatchResolution{Selection: selection}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	row, child, err := s.listingScope(ctx, owner, selection.StoreID, ListingScope{Site: selection.Site, Logistic: selection.Logistic})
	if err != nil {
		return result, err
	}
	if selection.Site == "CBT" || selection.Logistic == "" || row.marketsStatus != "verified" {
		return result, ErrSiteNotAuthorized
	}
	if row.expires == nil || !row.expires.After(time.Now().Add(90*time.Second)) {
		return result, ErrListingTokenExpired
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return result, err
	}
	scope := ListingScope{Site: selection.Site, Logistic: selection.Logistic}
	candidate, readErr := readImportIdentityCandidate(owner, row.sellerID, auth.Markets, scope, child, selection.ItemID, s.importSourceGetter(ctx, auth.AccessToken))
	current, seller, err := s.listingScope(ctx, owner, selection.StoreID, scope)
	if err != nil {
		return result, err
	}
	if seller != child || current.sellerID != row.sellerID || current.marketsStatus != row.marketsStatus ||
		!bytes.Equal(current.marketsJSON, row.marketsJSON) || !bytes.Equal(current.accessCipher, row.accessCipher) ||
		current.expires == nil || !current.expires.After(time.Now()) {
		return result, ErrListingAuthorizationChanged
	}
	result.Merchant = row.sellerID
	result.ObservedAt = time.Now()
	result.AccessHash = sha256.Sum256(row.accessCipher)
	result.MarketsHash = sha256.Sum256(row.marketsJSON)
	if readErr != nil {
		// No complete overlap proof is produced by this first reader.
		// An unresolved source therefore blocks the entire verified merchant.
		return result, readErr
	}
	result.Identity = &candidate
	return result, nil
}
