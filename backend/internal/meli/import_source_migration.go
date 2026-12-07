package meli

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

var ErrImportMigrationPending = errors.New("legacy import migration evidence requires review")

type ImportMigratedVariant struct {
	Variation json.Number `json:"variation_id"`
	Parent    string      `json:"new_item_id"`
	UP        string      `json:"new_user_product_id"`
	Status    string      `json:"migration_status"`
	Completed *time.Time  `json:"migration_completed"`
}

type ImportSourceMigration struct {
	LegacyParent string                  `json:"item_id"`
	Site         string                  `json:"site_id"`
	Completed    json.RawMessage         `json:"migration_completed"`
	Activated    json.RawMessage         `json:"activation_completed"`
	Variants     []ImportMigratedVariant `json:"new_items"`
}

// The status endpoint is forward-only and accepts an old CBT parent.
// parent_id is an internal item identifier, NOT the merchant ID.
func readImportMigration(parent ImportSourceItem, get importGetter) (*ImportSourceMigration, error) {
	var migration ImportSourceMigration
	if err := get("/marketplace/items/"+parent.ID+"/migration_live_listing", &migration); err != nil {
		// Never interpret a 400/404/401/429 as proof of no migration.
		return nil, err
	}
	if migration.LegacyParent != parent.ID || migration.Site != "CBT" {
		return nil, ErrListingIdentity
	}
	// Official UPTIN docs specify HTTP 200 + null root timestamps + [] for a
	// not-yet-started migration. Missing fields, HTTP 400 (migration pending),
	// 404 and other errors are not proof of a Legacy item and fail closed.
	if migration.Variants == nil || len(migration.Completed) == 0 || len(migration.Activated) == 0 {
		return nil, ErrImportMigrationPending
	}
	if string(migration.Completed) == "null" && string(migration.Activated) == "null" && len(migration.Variants) == 0 {
		return nil, nil
	}
	complete := func(raw json.RawMessage) bool {
		var stamp *time.Time
		return json.Unmarshal(raw, &stamp) == nil && stamp != nil && !stamp.IsZero()
	}
	if !complete(migration.Completed) || !complete(migration.Activated) || len(migration.Variants) < 2 || len(migration.Variants) > 100 {
		return nil, ErrImportMigrationPending
	}
	var old []struct {
		ID json.Number `json:"id"`
	}
	if json.Unmarshal(parent.Variations, &old) != nil || len(old) != len(migration.Variants) {
		return nil, ErrImportMigrationPending
	}
	oldIDs := map[string]bool{}
	for _, variant := range old {
		if !sellerID.MatchString(variant.ID.String()) || oldIDs[variant.ID.String()] {
			return nil, ErrImportMigrationPending
		}
		oldIDs[variant.ID.String()] = true
	}
	roots, ups := map[string]bool{}, map[string]bool{}
	for _, v := range migration.Variants {
		if v.Status != "completed" || v.Completed == nil || v.Completed.IsZero() || !oldIDs[v.Variation.String()] || !listingID.MatchString(v.Parent) ||
			!strings.HasPrefix(v.Parent, "CBT") || v.Parent == parent.ID || !importUPID.MatchString(v.UP) ||
			roots[v.Parent] || ups[v.UP] {
			return nil, ErrImportMigrationPending
		}
		delete(oldIDs, v.Variation.String())
		roots[v.Parent], ups[v.UP] = true, true
	}
	slices.SortFunc(migration.Variants, func(a, b ImportMigratedVariant) int {
		return strings.Compare(a.Variation.String(), b.Variation.String())
	})
	return &migration, nil
}

// Resolve the old entry through a surviving authorized current member. A
// closed migrated target may no longer be in the current Family. Absence
// alone proves nothing: confirm its UP and closed parent independently.
func resolveMigratedImport(owner, merchant string, markets []Marketplace, preferred ListingScope, migration ImportSourceMigration, get importGetter) (ImportSource, error) {
	for _, migrated := range migration.Variants {
		var root ImportSourceItem
		if err := get("/marketplace/items/"+migrated.Parent+"?include_attributes=all", &root); err != nil {
			return ImportSource{}, err
		}
		if root.ID != migrated.Parent || root.Site != "CBT" || root.Seller.String() != merchant {
			return ImportSource{}, ErrImportMigrationPending
		}
		// A closed parent is not a reliable current entry. It may still
		// supply historical proof once a surviving member identifies Family.
		if root.Status == "closed" {
			continue
		}
		links := slices.Clone(root.Markets)
		slices.SortFunc(links, func(a, b importLink) int {
			ap := a.Site == preferred.Site && a.Logistic == preferred.Logistic
			bp := b.Site == preferred.Site && b.Logistic == preferred.Logistic
			if ap != bp {
				if ap {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Item, b.Item)
		})
		for _, link := range links {
			for _, market := range markets {
				if market.SiteID != link.Site || market.LogisticType != link.Logistic {
					continue
				}
				result, err := readImportSourceMode(owner, merchant, markets, ListingScope{Site: link.Site, Logistic: link.Logistic}, market.UserID.String(), link.Item, get, false)
				if err != nil {
					return ImportSource{}, err
				}
				if result.Key.Model != "up" || !slices.ContainsFunc(result.Variants, func(v ImportSourceVariant) bool {
					return v.UP.ID == migrated.UP && slices.ContainsFunc(v.Parents, func(p ImportSourceItem) bool { return p.ID == migrated.Parent })
				}) {
					return ImportSource{}, ErrImportMigrationPending
				}
				result.Migration = &migration
				for _, old := range migration.Variants {
					if slices.ContainsFunc(result.Variants, func(v ImportSourceVariant) bool { return v.UP.ID == old.UP }) {
						continue
					}
					var up ImportSourceUP
					var parent ImportSourceItem
					if err := get("/user-products/"+old.UP, &up); err != nil {
						return ImportSource{}, err
					}
					if err := get("/marketplace/items/"+old.Parent+"?include_attributes=all", &parent); err != nil {
						return ImportSource{}, err
					}
					proof := ImportHistoricalMember{UP: up, Parent: parent}
					if !validImportHistoricalMember(result.Key, old, proof) {
						return ImportSource{}, ErrImportMigrationPending
					}
					result.HistoricalMembers = append(result.HistoricalMembers, proof)
				}
				if !importMigrationMatches(result, &migration) {
					return ImportSource{}, ErrImportMigrationPending
				}
				return result, nil
			}
		}
	}
	return ImportSource{}, ErrImportMigrationPending
}

func validImportHistoricalMember(key ImportSourceKey, old ImportMigratedVariant, proof ImportHistoricalMember) bool {
	up, parent := proof.UP, proof.Parent
	return importUPID.MatchString(old.UP) && listingID.MatchString(old.Parent) && strings.HasPrefix(old.Parent, "CBT") &&
		up.ID == old.UP && up.Seller.String() == key.Merchant && up.Family.String() == key.ID &&
		parent.ID == old.Parent && parent.Site == "CBT" && parent.Seller.String() == key.Merchant && parent.Status == "closed" &&
		(parent.Siteless == old.UP || parent.UP == expectedCBTParentUPID(old.UP)) &&
		(parent.Siteless == "" || parent.Siteless == old.UP) &&
		(parent.UP == "" || parent.UP == expectedCBTParentUPID(old.UP)) &&
		(parent.Family == "" || parent.Family.String() == key.ID)
}
