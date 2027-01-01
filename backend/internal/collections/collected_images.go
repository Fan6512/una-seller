package collections

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// After activation the original collection can be deleted (ON DELETE SET NULL).
// Still require the source link to activate a new wall.
const collectedProductSQL = `owner_user_id=$1::uuid AND id=$2::uuid AND published_listing_source IS NULL
 AND NOT EXISTS(SELECT 1 FROM app.meli_copy_tasks t WHERE t.product_id=own_products.id)`

func (s *Store) IsCollectedImagesManaged(ctx context.Context, owner, id string) (bool, error) {
	if !ValidUserID(owner) || !ValidUserID(id) {
		return false, ErrNotFound
	}
	var managed bool
	err := s.DB.QueryRow(ctx, "SELECT collected_images_managed FROM app.own_products WHERE "+collectedProductSQL, owner, id).Scan(&managed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	return managed, err
}

func collectedSnapshot(ctx context.Context, db copyImageQuery, owner, id string, revision int64, lock bool) (ListingFields, map[string][]string, error) {
	var f ListingFields
	if !ValidUserID(owner) || !ValidUserID(id) {
		return f, nil, ErrNotFound
	}
	query := "SELECT revision,archived_at IS NOT NULL,collected_images_managed,listing_fields,images,variants FROM app.own_products WHERE " + collectedProductSQL + " AND source_product_id IS NOT NULL"
	if lock {
		query += " FOR UPDATE OF own_products"
	}
	var current int64
	var archived, managed bool
	var fields, images, variants []byte
	err := db.QueryRow(ctx, query, owner, id).Scan(&current, &archived, &managed, &fields, &images, &variants)
	if errors.Is(err, pgx.ErrNoRows) {
		return f, nil, ErrNotFound
	}
	if err != nil {
		return f, nil, err
	}
	if archived {
		return f, nil, ErrProductArchived
	}
	if managed || current != revision {
		return f, nil, ErrDraftConflict
	}
	if err = json.Unmarshal(fields, &f); err != nil {
		return f, nil, err
	}
	if f.Images == nil {
		if err = json.Unmarshal(images, &f.Images); err != nil {
			return f, nil, err
		}
	}
	if f.Variants == nil {
		if err = json.Unmarshal(variants, &f.Variants); err != nil {
			return f, nil, err
		}
	}
	groups := map[string][]string{"": {}}
	if f.Images != nil {
		for _, im := range *f.Images {
			groups[""] = append(groups[""], im.URL)
		}
	}
	if f.Variants != nil {
		for i, v := range *f.Variants {
			key := collectedVariantKey(i, v)
			if _, exists := groups[key]; exists {
				return f, nil, ErrCopyImageEditInvalid
			}
			groups[key] = v.ImageURLs
		}
	}
	return f, groups, nil
}

func collectedVariantKey(i int, v ListingVariant) string {
	if v.VariantID != "" {
		return v.VariantID
	}
	return "#" + strconv.Itoa(i)
}

func (s *Store) CollectedImageSources(ctx context.Context, owner, id string, revision int64) (map[string][]string, error) {
	_, groups, err := collectedSnapshot(ctx, s.DB, owner, id, revision, false)
	return groups, err
}

// Only a nil map requests an explicitly empty wall. A partial import must
// never replace the saved selection. No download happens under the row lock.
func (s *Store) AttachCollectedImages(ctx context.Context, owner, id string, revision int64, assets map[string][]string) (CopyImageState, error) {
	var out CopyImageState
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	f, groups, err := collectedSnapshot(ctx, tx, owner, id, revision, true)
	if err != nil {
		return out, err
	}
	next := f
	next.VariantIdentityVersion = 1
	if err = prepareVariantIdentity(&next, f); err != nil {
		return out, err
	}
	if assets != nil {
		if len(groups) != len(assets) || len(assets[""]) == 0 {
			return out, ErrCopyImageEditInvalid
		}
		targets := map[string]string{"": ""}
		if f.Variants != nil {
			for i, v := range *f.Variants {
				targets[collectedVariantKey(i, v)] = (*next.Variants)[i].VariantID
			}
		}
		for key, urls := range groups {
			ids, ok := assets[key]
			if !ok || len(ids) != len(urls) {
				return out, ErrCopyImageEditInvalid
			}
			seen := map[string]bool{}
			var slots []CopyImageSelection
			for _, asset := range ids {
				asset = strings.ToLower(asset)
				if seen[asset] {
					continue
				}
				seen[asset] = true
				slots = append(slots, CopyImageSelection{AssetID: asset})
			}
			if len(slots) > 60 || key != "" && len(slots) > 30 {
				return out, ErrCopyImageEditInvalid
			}
			if err = setCopyImageGroup(ctx, tx, owner, id, targets[key], slots); err != nil {
				return out, err
			}
		}
	}
	patch, err := json.Marshal(map[string]any{"variant_identity_version": 1, "variants": next.Variants})
	if err != nil {
		return out, err
	}
	_, err = tx.Exec(ctx, "UPDATE app.own_products SET collected_images_managed=true,revision=revision+1,updated_at=clock_timestamp(),listing_fields=listing_fields || $3::jsonb WHERE owner_user_id=$1::uuid AND id=$2::uuid", owner, id, string(patch))
	if err != nil {
		return out, err
	}
	out, err = readCopyImageState(ctx, tx, owner, id, true)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
