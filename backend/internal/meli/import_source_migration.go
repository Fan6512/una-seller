package meli

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

var ErrImportMigrationPending = errors.New("legacy import migration evidence requires review")

// Only the documented UPTIN HTTP 400 message is a timed migration wait.
// The raw response is neither retained nor surfaced to the user.
const importMigrationLifetime = 24 * time.Hour

type importMigrationWaitError struct {
	until   time.Time
	tooLong bool
}

func (e *importMigrationWaitError) Error() string { return "legacy import migration in progress" }

func isImportMigrationPath(path string) bool {
	const prefix, suffix = "/marketplace/items/", "/migration_live_listing"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	return strings.HasPrefix(id, "CBT") && listingID.MatchString(id)
}

func classifyImportMigrationWait(path string, status int, body []byte, retryAfter string, now time.Time) error {
	if status != http.StatusBadRequest || !isImportMigrationPath(path) {
		return nil
	}
	var response struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &response) != nil || response.Message != "The item variations are not migrated yet" {
		return nil
	}
	until := now.Add(time.Minute)
	value := strings.TrimSpace(retryAfter)
	// A valid nonnegative decimal beyond the representable duration is
	// still a long provider wait, not a missing Retry-After.
	if value != "" && strings.Trim(value, "0123456789") == "" {
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err != nil || seconds > uint64(importMigrationLifetime/time.Second) {
			return &importMigrationWaitError{tooLong: true}
		}
	}
	if remote := importSourceRetryDeadline(value, now); remote.After(until) {
		until = remote
	}
	return &importMigrationWaitError{until: until, tooLong: until.After(now.Add(importMigrationLifetime))}
}

func importMigrationWaitDelay(err error, now time.Time) (time.Duration, bool) {
	var pending *importMigrationWaitError
	if !errors.As(err, &pending) || pending == nil {
		return 0, false
	}
	if pending.tooLong {
		return importMigrationLifetime + time.Second, true
	}
	return max(time.Minute, pending.until.Sub(now)), true
}

// The persisted claim count includes earlier work as well as migration
// polls; using it conservatively avoids a new counter or restart reset.
// The cap applies only to local backoff, never to provider Retry-After.
func importMigrationPollBackoff(attempts int) time.Duration {
	switch {
	case attempts <= 1:
		return time.Minute
	case attempts == 2:
		return 2 * time.Minute
	case attempts == 3:
		return 4 * time.Minute
	case attempts == 4:
		return 8 * time.Minute
	case attempts == 5:
		return 15 * time.Minute
	default:
		return 30 * time.Minute
	}
}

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

// Resolve the old entry to the same current Family key as a direct UP read.
// A split family or missing migrated member never yields a legacy candidate.
func resolveMigratedImport(owner, merchant string, markets []Marketplace, preferred ListingScope, migration ImportSourceMigration, get importGetter) (ImportSource, error) {
	return resolveMigratedImportMode(owner, merchant, markets, preferred, migration, get, false)
}

func resolveMigratedImportMode(owner, merchant string, markets []Marketplace, preferred ListingScope, migration ImportSourceMigration, get importGetter, batchFamily bool) (ImportSource, error) {
	// The official new parent contains marketplace_items. Try the first
	// migrated parent, with deterministic preference for the selected site.
	var root ImportSourceItem
	first := migration.Variants[0]
	if err := get("/marketplace/items/"+first.Parent+"?include_attributes=all", &root); err != nil {
		return ImportSource{}, err
	}
	if root.ID != first.Parent || root.Site != "CBT" || root.Seller.String() != merchant {
		return ImportSource{}, ErrListingIdentity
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
			result, err := readImportSourceWithMode(owner, merchant, markets, ListingScope{Site: link.Site, Logistic: link.Logistic}, market.UserID.String(), link.Item, get, importSourceReadMode{batchFamily: batchFamily})
			if err != nil {
				return ImportSource{}, err
			}
			if result.Key.Model != "up" {
				return ImportSource{}, ErrImportMigrationPending
			}
			for _, old := range migration.Variants {
				if !slices.ContainsFunc(result.Variants, func(v ImportSourceVariant) bool {
					return v.UP.ID == old.UP && slices.ContainsFunc(v.Parents, func(p ImportSourceItem) bool { return p.ID == old.Parent })
				}) {
					return ImportSource{}, ErrImportMigrationPending
				}
			}
			result.Migration = &migration
			return result, nil
		}
	}
	return ImportSource{}, ErrImportMigrationPending
}
