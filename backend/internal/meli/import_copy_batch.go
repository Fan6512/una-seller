package meli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Initial bounded batch contract. Not a public route or a persistent claim.
const maxCopyBatchSelections = 100

var errCopyBatchSelection = errors.New("invalid copy batch selection")

// Only explicit selection coordinates; no client-provided Family, parent,
// merchant, source title, owner or target store participates in deduplication.
type copyBatchSelection struct {
	StoreID  string `json:"store_id"`
	Site     string `json:"site_id"`
	Logistic string `json:"logistic_type"`
	ItemID   string `json:"item_id"`
}

// Normalize the immutable request set before authorization and persistence.
// Reordering or repeating an identical row is a replay of the same set;
// changing any coordinate is a different request. Different sites remain
// distinct until the server has verified their source identity.
func normalizeCopyBatchSelections(in []copyBatchSelection) ([]copyBatchSelection, string, error) {
	if len(in) == 0 || len(in) > maxCopyBatchSelections {
		return nil, "", errCopyBatchSelection
	}
	out := make([]copyBatchSelection, 0, len(in))
	seen := make(map[copyBatchSelection]bool, len(in))
	for _, v := range in {
		if !validUUID(v.StoreID) || len(v.Site) != 3 || v.Site == "CBT" ||
			!listingID.MatchString(v.ItemID) || !strings.HasPrefix(v.ItemID, v.Site) ||
			strings.TrimSpace(v.Logistic) != v.Logistic || len(v.Logistic) == 0 || len(v.Logistic) > 64 {
			return nil, "", errCopyBatchSelection
		}
		v.StoreID = strings.ToLower(v.StoreID)
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b copyBatchSelection) int {
		for _, pair := range [][2]string{{a.StoreID, b.StoreID}, {a.Site, b.Site}, {a.Logistic, b.Logistic}, {a.ItemID, b.ItemID}} {
			if c := strings.Compare(pair[0], pair[1]); c != 0 {
				return c
			}
		}
		return 0
	})
	payload, err := json.Marshal(out)
	if err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256(payload)
	return out, hex.EncodeToString(digest[:]), nil
}

// Only call after readImportProductSegment has returned a complete verified
// candidate. The existing source reader resolves selected migrated Legacy
// entries to the current UP Family; never infer migration from a CBT ID.
// This key is scoped by the caller's batch ID in the future claim transaction,
// not an account-wide identity or a permission check.
func copyBatchVerifiedKey(candidate importProductCandidate, owner, merchant string) (ImportSourceKey, error) {
	key := candidate.Source.Key
	if !validUUID(owner) || !sellerID.MatchString(merchant) ||
		key.Owner != owner || key.Merchant != merchant {
		return ImportSourceKey{}, ErrListingIdentity
	}
	switch key.Model {
	case "legacy":
		if !strings.HasPrefix(key.ID, "CBT") || !listingID.MatchString(key.ID) {
			return ImportSourceKey{}, ErrImportConversionReview
		}
	case "up":
		if !sellerID.MatchString(key.ID) {
			return ImportSourceKey{}, ErrImportConversionReview
		}
	default:
		return ImportSourceKey{}, ErrImportConversionReview
	}
	return key, nil
}
