package collections

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5"
)

var ErrCopyImageEditInvalid = errors.New("invalid managed image edit")

type CopyImageSlot struct {
	VariantKey string  `json:"variant_key"`
	Position   int     `json:"position"`
	State      string  `json:"state"`
	AssetID    *string `json:"asset_id"`
	ErrorCode  string  `json:"error_code"`
	Attempts   int     `json:"attempts"`
	CanRetry   bool    `json:"can_retry"`
	AssetBytes int     `json:"asset_bytes,omitempty"`
}

// PublicationBlocked is only the copy-task block; null means no such task.
// Neither false nor null is platform approval.
// LocalReady is eligibility for the next publication-preparation step,
// not permission to call the official create API. Target-specific picture
// mapping, category rules, authorization and capacity remain separate gates.
type CopyImageState struct {
	Revision           int64           `json:"revision"`
	Slots              []CopyImageSlot `json:"slots"`
	Review             json.RawMessage `json:"source_review"`
	ReviewConfirmed    bool            `json:"review_confirmed"`
	LocalReady         bool            `json:"local_ready"`
	PublicationBlocked *bool           `json:"publication_blocked"`
	Reasons            []string        `json:"reasons"`
}

type CopyImageSelection struct {
	Position *int   `json:"position,omitempty"` // existing slot in this group
	AssetID  string `json:"asset_id,omitempty"` // independently verified owner asset
}

type CopyImageEdit struct {
	ExpectedRevision int64                 `json:"expected_revision"`
	Action           string                `json:"action"` // set_group, retry, confirm_review
	VariantKey       string                `json:"variant_key"`
	Position         *int                  `json:"position,omitempty"`
	Slots            *[]CopyImageSelection `json:"slots,omitempty"`
}

type copyImageQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Store) GetCopyImageState(ctx context.Context, owner, product string) (CopyImageState, error) {
	return readCopyImageState(ctx, s.DB, owner, product, false)
}

// Image review follows completed OwnProduct ownership, not task kind. A future
// batch child also creates one independent product and must share this same
// image readiness, retry and review lifecycle as a single-copy product.
// Admit only active products before accepting uploaded bytes. Historical image
// state stays readable. Already admitted original uploads may finish independently;
// attaching an original still requires the active-product CAS in EditCopyImages.
func (s *Store) CheckCopyImageUpload(ctx context.Context, owner, product string) error {
	_, err := readCopyImageState(ctx, s.DB, owner, product, true)
	return err
}

// LockedCopyImageState reads readiness under the publication handoff's product lock.
func LockedCopyImageState(ctx context.Context, tx pgx.Tx, owner, product string) (CopyImageState, error) {
	return readCopyImageState(ctx, tx, owner, product, true)
}

func readCopyImageState(ctx context.Context, db copyImageQuery, owner, product string, activeOnly bool) (CopyImageState, error) {
	if !ValidUserID(owner) || !ValidUserID(product) {
		return CopyImageState{}, ErrNotFound
	}
	var out CopyImageState
	var rawFields, rawSlots []byte
	var reviewed int64
	var archived bool
	err := db.QueryRow(ctx, `SELECT p.archived_at IS NOT NULL,p.revision,p.listing_fields,
 COALESCE(t.review,'[]'::jsonb),COALESCE(t.copy_reviewed_revision,0),t.publication_blocked,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('variant_key',r.variant_key,'position',r.position,'state',r.state,
 'asset_id',r.asset_id,'asset_bytes',COALESCE(a.byte_size,0),'error_code',r.copy_error_code,'attempts',r.copy_attempts,
 'can_retry',r.state='failed' AND r.source_url IS NOT NULL) ORDER BY r.variant_key,r.position)
 FROM app.media_refs r LEFT JOIN app.media_assets a ON a.owner_user_id=r.owner_user_id AND a.id=r.asset_id
 WHERE r.owner_user_id=p.owner_user_id AND r.own_product_id=p.id),'[]'::jsonb)
 FROM app.own_products p LEFT JOIN app.meli_copy_tasks t ON t.owner_user_id=p.owner_user_id AND t.product_id=p.id AND t.state='completed'
 WHERE p.owner_user_id=$1::uuid AND p.id=$2::uuid AND (t.product_id IS NOT NULL OR p.collected_images_managed)`, owner, product).
		Scan(&archived, &out.Revision, &rawFields, &out.Review, &reviewed, &out.PublicationBlocked, &rawSlots)
	if errors.Is(err, pgx.ErrNoRows) {
		return CopyImageState{}, ErrNotFound
	}
	if err != nil {
		return CopyImageState{}, err
	}
	if activeOnly && archived {
		return CopyImageState{}, ErrProductArchived
	}
	var f ListingFields
	if err := json.Unmarshal(rawFields, &f); err != nil {
		return CopyImageState{}, err
	}
	if err := json.Unmarshal(rawSlots, &out.Slots); err != nil {
		return CopyImageState{}, err
	}
	var review []struct {
		Code string
	}
	if err := json.Unmarshal(out.Review, &review); err != nil {
		return CopyImageState{}, err
	}
	out.ReviewConfirmed = true
	for _, item := range review {
		// Only current slots/missing main images resolve image review.
		// All unknown and non-image issues require explicit saved review.
		if item.Code != "images_missing" && item.Code != "image_url_missing" && reviewed != out.Revision {
			out.ReviewConfirmed = false
		}
	}
	out.Reasons = copyImageReadiness(f, out.Slots, out.ReviewConfirmed)
	out.LocalReady = len(out.Reasons) == 0
	return out, nil
}

func copyImageReadiness(f ListingFields, slots []CopyImageSlot, reviewConfirmed bool) []string {
	reasons := []string{}
	if f.Validate() != nil || f.Titles.exceedsRegionalLimits() {
		reasons = append(reasons, "invalid_fields")
	}
	// Every current publication mode requires English base copy.
	// Regional overrides and official required attributes are target gates.
	if f.Descriptions == nil || publication.ValidateEnglishCopy(f.Titles.English, f.Descriptions.English) != nil {
		reasons = append(reasons, "copy_missing")
	}
	if f.CategoryID == "" {
		reasons = append(reasons, "category_missing")
	}
	if f.WeightG == "" || f.LengthCM == "" || f.WidthCM == "" || f.HeightCM == "" {
		reasons = append(reasons, "package_missing")
	}
	groups := map[string]int{"": 0}
	skus := map[string]bool{}
	validVariant := func(sku string, qty *int, net *string) bool {
		valid := strings.TrimSpace(sku) == sku && sku != "" && utf8.RuneCountInString(sku) <= 120 &&
			!skus[sku] && qty != nil && validAvailableQuantity(qty) && net != nil &&
			listingMoney(*net) && strings.Trim(*net, "0.") != ""
		skus[sku] = true
		return valid
	}
	skuReady := true
	if f.Variants == nil || len(*f.Variants) == 0 {
		skuReady = validVariant(f.SellerSKU, f.AvailableQuantity, f.TargetNetProceedsUSD)
	} else {
		if f.VariantIdentityVersion != 1 {
			skuReady = false
		}
		for _, v := range *f.Variants {
			_, duplicate := groups[v.VariantID]
			if duplicate || !variantIDPattern.MatchString(v.VariantID) || !validVariant(v.SellerSKU, v.AvailableQuantity, v.TargetNetProceedsUSD) {
				skuReady = false
			}
			groups[v.VariantID] = 0
		}
	}
	if !skuReady {
		reasons = append(reasons, "sku_price_or_stock_missing")
	}
	imagesReady := true
	oversized := false
	seenAssets := map[[2]string]bool{}
	for _, slot := range slots {
		if slot.AssetBytes > publication.MaxPictureBytes {
			oversized = true
		}
		if slot.AssetID != nil {
			key := [2]string{slot.VariantKey, strings.ToLower(*slot.AssetID)}
			if seenAssets[key] {
				imagesReady = false
			}
			seenAssets[key] = true
		}
		next, ok := groups[slot.VariantKey]
		if !ok || slot.Position != next || slot.State != "ready" || slot.AssetID == nil || !ValidUserID(*slot.AssetID) {
			imagesReady = false
		}
		if ok {
			groups[slot.VariantKey]++
		}
	}
	for _, count := range groups {
		if count == 0 {
			imagesReady = false
		}
	}
	if oversized {
		reasons = append(reasons, "image_too_large")
	}
	if !imagesReady {
		reasons = append(reasons, "images_not_ready")
	}
	if !reviewConfirmed {
		reasons = append(reasons, "source_review_required")
	}
	return reasons
}

type currentCopySlot struct {
	position      int
	source, asset *string
	state, code   string
	attempts      int
	due           time.Time
}

// EditCopyImages serializes with ordinary product saves and worker finish.
// Existing slots are preserved at identical coordinates; only removed,
// reordered or replaced slots lose leases. No object is deleted.
func (s *Store) EditCopyImages(ctx context.Context, owner, product string, in CopyImageEdit) (CopyImageState, error) {
	if !ValidUserID(owner) || !ValidUserID(product) {
		return CopyImageState{}, ErrNotFound
	}
	if in.ExpectedRevision < 1 || (in.VariantKey != "" && !variantIDPattern.MatchString(in.VariantKey)) {
		return CopyImageState{}, ErrCopyImageEditInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return CopyImageState{}, err
	}
	defer tx.Rollback(ctx)
	var revision int64
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT revision,listing_fields FROM app.own_products
 WHERE owner_user_id=$1::uuid AND id=$2::uuid AND `+managedImagesSQL+` AND archived_at IS NULL
 FOR UPDATE OF own_products`, owner, product).Scan(&revision, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return CopyImageState{}, ErrNotFound
	}
	if err != nil {
		return CopyImageState{}, err
	}
	if revision != in.ExpectedRevision {
		return CopyImageState{}, ErrDraftConflict
	}
	var f ListingFields
	if err := json.Unmarshal(raw, &f); err != nil {
		return CopyImageState{}, err
	}
	limit := 60
	if in.VariantKey != "" {
		limit = 30
		found := false
		if f.Variants != nil {
			for _, v := range *f.Variants {
				if v.VariantID == in.VariantKey {
					found = true
				}
			}
		}
		if !found {
			return CopyImageState{}, ErrCopyImageEditInvalid
		}
	}
	switch in.Action {
	case "confirm_review":
		if in.VariantKey != "" || in.Position != nil || in.Slots != nil {
			return CopyImageState{}, ErrCopyImageEditInvalid
		}
		// User confirmation acknowledges source ambiguities only; it cannot
		// bypass current required fields, images or official target checks.
		_, err = tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET copy_reviewed_revision=$3,updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND product_id=$2::uuid AND state='completed'`, owner, product, revision)
	case "retry":
		if in.Position == nil || *in.Position < 0 || *in.Position >= limit || in.Slots != nil {
			return CopyImageState{}, ErrCopyImageEditInvalid
		}
		tag, e := tx.Exec(ctx, `UPDATE app.media_refs SET state='pending',copy_attempts=0,copy_next_due_at=clock_timestamp(),
 copy_error_code='',copy_lease_token=NULL,copy_lease_until=NULL
 WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND variant_key=$3 AND position=$4
 AND state='failed' AND source_url IS NOT NULL`, owner, product, in.VariantKey, *in.Position)
		if e != nil {
			return CopyImageState{}, e
		}
		if tag.RowsAffected() != 1 {
			return CopyImageState{}, ErrCopyImageEditInvalid
		}
	case "set_group":
		if in.Slots == nil || in.Position != nil || len(*in.Slots) > limit {
			return CopyImageState{}, ErrCopyImageEditInvalid
		}
		if err := setCopyImageGroup(ctx, tx, owner, product, in.VariantKey, *in.Slots); err != nil {
			return CopyImageState{}, err
		}
	default:
		return CopyImageState{}, ErrCopyImageEditInvalid
	}
	if err != nil {
		return CopyImageState{}, err
	}
	if in.Action != "confirm_review" {
		// Invalidate stale publication approvals and competing editor saves.
		if _, err := tx.Exec(ctx, `UPDATE app.own_products SET revision=revision+1,updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, product); err != nil {
			return CopyImageState{}, err
		}
		// Image-only edits do not invalidate an explicit review of other fields.
		if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET copy_reviewed_revision=CASE
 WHEN copy_reviewed_revision=$3 THEN $3+1 ELSE copy_reviewed_revision END,updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND product_id=$2::uuid`, owner, product, revision); err != nil {
			return CopyImageState{}, err
		}
	}
	out, err := readCopyImageState(ctx, tx, owner, product, false)
	if err != nil {
		return CopyImageState{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CopyImageState{}, err
	}
	return out, nil
}

func setCopyImageGroup(ctx context.Context, tx pgx.Tx, owner, product, variant string, desired []CopyImageSelection) error {
	rows, err := tx.Query(ctx, `SELECT position,source_url,asset_id::text,state,copy_error_code,copy_attempts,copy_next_due_at
 FROM app.media_refs WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND variant_key=$3 ORDER BY position FOR UPDATE`, owner, product, variant)
	if err != nil {
		return err
	}
	old := map[int]currentCopySlot{}
	for rows.Next() {
		var slot currentCopySlot
		if err := rows.Scan(&slot.position, &slot.source, &slot.asset, &slot.state, &slot.code, &slot.attempts, &slot.due); err != nil {
			rows.Close()
			return err
		}
		old[slot.position] = slot
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	seen, unchanged := map[int]bool{}, map[int]bool{}
	seenAssets := map[string]bool{}
	for i, choice := range desired {
		asset := strings.ToLower(choice.AssetID)
		if (choice.Position == nil) == (choice.AssetID == "") {
			return ErrCopyImageEditInvalid
		}
		if choice.Position != nil {
			pos := *choice.Position
			slot, ok := old[pos]
			if !ok || seen[pos] {
				return ErrCopyImageEditInvalid
			}
			seen[pos] = true
			unchanged[i] = pos == i
			if slot.asset != nil {
				asset = strings.ToLower(*slot.asset)
			}
		} else {
			if !ValidUserID(choice.AssetID) {
				return ErrCopyImageEditInvalid
			}
			var owns bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM app.media_assets WHERE owner_user_id=$1::uuid AND id=$2::uuid)", owner, choice.AssetID).Scan(&owns); err != nil {
				return err
			}
			if !owns {
				return ErrCopyImageEditInvalid
			}
		}
		// Only the requested group must be unique. Other SKU groups may
		// independently reference the same immutable asset.
		if asset != "" {
			if seenAssets[asset] {
				return ErrCopyImageEditInvalid
			}
			seenAssets[asset] = true
		}
	}
	// Delete only affected coordinates, then insert moved/new slots. A moved
	// pending slot retains its consumed attempts and due time but not its lease.
	for pos := range old {
		if unchanged[pos] {
			continue
		}
		if _, err := tx.Exec(ctx, "DELETE FROM app.media_refs WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND variant_key=$3 AND position=$4", owner, product, variant, pos); err != nil {
			return err
		}
	}
	for i, choice := range desired {
		if unchanged[i] {
			continue
		}
		if choice.Position != nil {
			slot := old[*choice.Position]
			_, err = tx.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,variant_key,position,source_url,asset_id,state,copy_error_code,copy_attempts,copy_next_due_at)
 VALUES($1::uuid,$2::uuid,$3,$4,$5,$6::uuid,$7,$8,$9,$10)`, owner, product, variant, i, slot.source, slot.asset, slot.state, slot.code, slot.attempts, slot.due)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO app.media_refs(owner_user_id,own_product_id,variant_key,position,asset_id,state)
 VALUES($1::uuid,$2::uuid,$3,$4,$5::uuid,'ready')`, owner, product, variant, i, choice.AssetID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
