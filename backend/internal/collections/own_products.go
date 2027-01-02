package collections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// CollectedSourceMaterials is read-only source evidence, never a listing draft.
type CollectedSourceMaterials struct {
	Description  *string  `json:"description"`
	BulletPoints []string `json:"bullet_points"`
	Provenance   string   `json:"provenance"`
}

type OwnProduct struct {
	ProductNumber   string        `json:"product_number"`
	Archived        bool          `json:"archived"`
	ID              string        `json:"id"`
	SourceProductID *string       `json:"source_product_id"`
	SourcePlatform  string        `json:"source_platform"`
	SourceSite      string        `json:"source_site"`
	SourceURL       string        `json:"source_url"`
	SourceTitle     string        `json:"source_title"`
	Title           string        `json:"title"`
	Description     string        `json:"description"`
	Notes           string        `json:"notes"`
	Price           *string       `json:"price"`
	Currency        *string       `json:"currency"`
	Category        *string       `json:"category"`
	BulletPoints    []string      `json:"bullet_points"`
	Images          []Image       `json:"images"`
	Variants        []Variant     `json:"variants"`
	ListingFields   ListingFields `json:"listing_fields"`
	Revision        int64         `json:"revision"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       time.Time     `json:"updated_at"`

	MainAssetID              *string                   `json:"main_asset_id"`
	ManagedCopyImages        bool                      `json:"managed_copy_images"`
	PublishedListingSource   *PublishedListingSource   `json:"published_listing_source,omitempty"`
	CollectedSourceMaterials *CollectedSourceMaterials `json:"collected_source_materials,omitempty"`
}

type OwnProductSummary struct {
	Revision        int64     `json:"revision"`
	ProductNumber   string    `json:"product_number"`
	Archived        bool      `json:"archived"`
	ID              string    `json:"id"`
	SourceProductID *string   `json:"source_product_id"`
	Title           string    `json:"title"`
	SourcePlatform  string    `json:"source_platform"`
	SourceSite      string    `json:"source_site"`
	Price           *string   `json:"price"`
	Currency        *string   `json:"currency"`
	MainAssetID     *string   `json:"main_asset_id"`
	MainImageURL    *string   `json:"main_image_url"`
	UpdatedAt       time.Time `json:"updated_at"`
	CreatedAt       time.Time `json:"created_at"`
}

type OwnProductListFilter struct {
	Archived      bool
	CreatedFrom   *time.Time
	CreatedBefore *time.Time
	Sort          string
}

type OwnProductEdit struct {
	Title            string         `json:"title"`
	Description      string         `json:"description"`
	Notes            string         `json:"notes"`
	ListingFields    *ListingFields `json:"listing_fields,omitempty"`
	ExpectedRevision int64          `json:"expected_revision"`
}

func (in OwnProductEdit) Validate() error {
	if (in.ListingFields == nil && strings.TrimSpace(in.Title) == "") || !validListingTitle(in.Title) ||
		utf8.RuneCountInString(in.Description) > 20000 || utf8.RuneCountInString(in.Notes) > 5000 ||
		in.ExpectedRevision < 1 {
		return errors.New("invalid product fields")
	}
	if in.ListingFields != nil {
		return in.ListingFields.ValidateDraft()
	}
	return nil
}

const mainAssetSQL = `(SELECT r.asset_id::text FROM app.media_refs r
 WHERE r.owner_user_id=own_products.owner_user_id AND r.own_product_id=own_products.id
 AND r.variant_key='' AND r.position=0 AND r.state='ready')`

const managedImagesSQL = `(collected_images_managed OR EXISTS(SELECT 1 FROM app.meli_copy_tasks t
 WHERE t.owner_user_id=own_products.owner_user_id AND t.product_id=own_products.id AND t.state='completed'))`

func (s *Store) GetOwnProduct(ctx context.Context, owner, id string) (OwnProduct, error) {
	if !ValidUserID(owner) || !ValidUserID(id) {
		return OwnProduct{}, ErrNotFound
	}
	var p OwnProduct
	var bullets, images, variants, listingJSON, publishedSource, collectedSource []byte
	var sourceStoreName string
	err := s.DB.QueryRow(ctx, `SELECT id::text,product_number::text,archived_at IS NOT NULL,source_product_id::text,source_platform,source_site,source_url,source_title,
    title,description,notes,price::text,currency,category,bullet_points,images,variants,revision,created_at,updated_at,listing_fields,
    `+managedImagesSQL+`,`+mainAssetSQL+`, published_listing_source,
    COALESCE((SELECT COALESCE(NULLIF(BTRIM(c.display_name),''),NULLIF(BTRIM(c.nickname),''),'')
        FROM app.meli_store_connections c WHERE c.owner_user_id=$2::uuid AND c.unbound_at IS NULL
        AND c.id::text=own_products.published_listing_source->>'store_id'
        AND c.seller_id=own_products.published_listing_source->>'merchant_id'),''),
    CASE WHEN collected_source_materials IS NOT NULL THEN collected_source_materials || '{"provenance":"promotion_snapshot"}'::jsonb
      ELSE (SELECT jsonb_build_object('description',sp.description,'bullet_points',sp.bullet_points,'provenance','current_source')
        FROM app.source_products sp WHERE sp.id=own_products.source_product_id AND sp.owner_user_id=own_products.owner_user_id)
    END
    FROM app.own_products WHERE id=$1::uuid AND owner_user_id=$2::uuid`, id, owner).
		Scan(&p.ID, &p.ProductNumber, &p.Archived, &p.SourceProductID, &p.SourcePlatform, &p.SourceSite, &p.SourceURL, &p.SourceTitle,
			&p.Title, &p.Description, &p.Notes, &p.Price, &p.Currency, &p.Category, &bullets, &images, &variants,
			&p.Revision, &p.CreatedAt, &p.UpdatedAt, &listingJSON, &p.ManagedCopyImages, &p.MainAssetID, &publishedSource, &sourceStoreName, &collectedSource)
	if errors.Is(err, pgx.ErrNoRows) {
		return OwnProduct{}, ErrNotFound
	}
	if err != nil {
		return OwnProduct{}, err
	}
	if err = json.Unmarshal(bullets, &p.BulletPoints); err != nil {
		return OwnProduct{}, err
	}
	if err = json.Unmarshal(images, &p.Images); err != nil {
		return OwnProduct{}, err
	}
	if err = json.Unmarshal(variants, &p.Variants); err != nil {
		return OwnProduct{}, err
	}
	if err = json.Unmarshal(listingJSON, &p.ListingFields); err != nil {
		return OwnProduct{}, err
	}
	if len(collectedSource) > 0 {
		if err = json.Unmarshal(collectedSource, &p.CollectedSourceMaterials); err != nil {
			return OwnProduct{}, err
		}
	}
	if len(publishedSource) > 0 {
		if err = json.Unmarshal(publishedSource, &p.PublishedListingSource); err != nil {
			return OwnProduct{}, err
		}
		if p.PublishedListingSource != nil {
			p.PublishedListingSource.StoreName = sourceStoreName
		}
	}
	return p, nil
}

func (s *Store) ListOwnProducts(ctx context.Context, owner, q string, filter OwnProductListFilter, limit, offset int) ([]OwnProductSummary, error) {
	return listOwnProducts(ctx, s.DB, owner, q, filter, limit, offset)
}

// Use typed exact keys without casting indexed columns. A number is not authorization.
func productSearchKeys(q string) (number *int64, id *string) {
	if ValidUserID(q) {
		return nil, &q
	}
	if n, err := strconv.ParseInt(q, 10, 64); err == nil && n >= 100001 && strconv.FormatInt(n, 10) == q {
		return &n, nil
	}
	return nil, nil
}

const ownProductListPredicate = `FROM app.own_products
    WHERE owner_user_id=$1::uuid AND (archived_at IS NOT NULL)=$5::bool AND ($2='' OR product_number=$6::bigint OR id=$7::uuid OR ($6 IS NULL AND $7 IS NULL AND strpos(lower(title),lower($2))>0))
      AND ($3::timestamptz IS NULL OR created_at >= $3::timestamptz)
      AND ($4::timestamptz IS NULL OR created_at < $4::timestamptz)`

func listOwnProducts(ctx context.Context, db productGroupQuerier, owner, q string, filter OwnProductListFilter, limit, offset int) ([]OwnProductSummary, error) {
	if !ValidUserID(owner) {
		return nil, ErrNotFound
	}
	if limit < 1 || limit > 100 || offset < 0 || offset > 100000 || len(q) > 200 {
		return nil, fmt.Errorf("invalid paging")
	}
	orderBy := "created_at DESC,id DESC"
	switch filter.Sort {
	case "", "created_at_desc":
	case "created_at_asc":
		orderBy = "created_at ASC,id ASC"
	default:
		return nil, fmt.Errorf("invalid product sort")
	}
	if filter.CreatedFrom != nil && filter.CreatedBefore != nil && !filter.CreatedFrom.Before(*filter.CreatedBefore) {
		return nil, fmt.Errorf("invalid created-at range")
	}
	var createdFrom, createdBefore any
	if filter.CreatedFrom != nil {
		createdFrom = *filter.CreatedFrom
	}
	if filter.CreatedBefore != nil {
		createdBefore = *filter.CreatedBefore
	}
	// Keep optional date bounds in one parameterized query for now. A generic
	// plan may scan more owner rows for a narrow date range; use conditional
	// predicates only if measured product-library scale warrants it.
	number, id := productSearchKeys(q)
	rows, err := db.Query(ctx, `SELECT id::text,product_number::text,archived_at IS NOT NULL,source_product_id::text,title,source_platform,source_site,price::text,
    currency,`+mainAssetSQL+`,CASE WHEN `+managedImagesSQL+` THEN NULL WHEN listing_fields ? 'images'
      THEN NULLIF(listing_fields->'images'->0->>'url','')
      ELSE images->0->>'url' END,updated_at,created_at,revision `+ownProductListPredicate+`
    ORDER BY `+orderBy+` LIMIT $8 OFFSET $9`, owner, q, createdFrom, createdBefore, filter.Archived, number, id, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []OwnProductSummary{}
	for rows.Next() {
		var item OwnProductSummary
		if err = rows.Scan(&item.ID, &item.ProductNumber, &item.Archived, &item.SourceProductID, &item.Title, &item.SourcePlatform, &item.SourceSite,
			&item.Price, &item.Currency, &item.MainAssetID, &item.MainImageURL, &item.UpdatedAt, &item.CreatedAt, &item.Revision); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *Store) ListOwnProductPage(ctx context.Context, owner, q string, filter OwnProductListFilter, limit, offset int, includeTotal bool) ([]OwnProductSummary, *int64, error) {
	if !includeTotal {
		items, err := s.ListOwnProducts(ctx, owner, q, filter, limit, offset)
		return items, nil, err
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)
	items, err := listOwnProducts(ctx, tx, owner, q, filter, limit, offset)
	if err != nil {
		return nil, nil, err
	}
	number, id := productSearchKeys(q)
	var total int64
	err = tx.QueryRow(ctx, `SELECT count(*) `+ownProductListPredicate, owner, q, filter.CreatedFrom, filter.CreatedBefore, filter.Archived, number, id).Scan(&total)
	if err != nil {
		return nil, nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return items, &total, nil
}

// transferProductGroupMembers removes a promoted source from the active AI input set.
// It keeps the member row as history and rebuilds each affected group's digest in
// the same transaction as the OwnProduct write.
func transferProductGroupMembers(ctx context.Context, tx pgx.Tx, owner, sourceID string) error {
	// Concurrency invariant: this UPDATE fires product_group_member_inputs_trigger.
	// Its AFTER trigger updates product_groups.input_digest and acquires the group
	// row lock before the digest is recomputed below. That lock serializes this
	// path with UpdateProductGroup; preserve the trigger or add an explicit group
	// row lock here before changing this ordering.
	rows, err := tx.Query(ctx, `UPDATE app.product_group_members
		SET lifecycle='transferred',updated_at=now()
		WHERE owner_user_id=$1::uuid AND source_product_id=$2::uuid AND lifecycle='active'
		RETURNING group_id::text`, owner, sourceID)
	if err != nil {
		return err
	}
	groupIDs := make([]string, 0, 1)
	for rows.Next() {
		var groupID string
		if err = rows.Scan(&groupID); err != nil {
			rows.Close()
			return err
		}
		groupIDs = append(groupIDs, groupID)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, groupID := range groupIDs {
		digest, digestErr := productGroupInputDigest(ctx, tx, owner, groupID)
		if digestErr != nil {
			return digestErr
		}
		if _, err = tx.Exec(ctx, `UPDATE app.product_groups
			SET revision=revision+1,
				facts_version=facts_version+CASE WHEN input_digest IS DISTINCT FROM $3 THEN 1 ELSE 0 END,
				input_digest=$3,updated_at=now()
			WHERE id=$1::uuid AND owner_user_id=$2::uuid`, groupID, owner, digest); err != nil {
			return err
		}
	}
	return nil
}

// Promote owns one source per own-product for this MVP. Transaction + source
// row lock serializes recaptures and competing approvals. Existing product
// reads are idempotent and never rewrite an already-approved edit.
func (s *Store) Promote(ctx context.Context, owner, sourceID string, expectedRevision int64) (OwnProduct, bool, error) {
	if !ValidUserID(owner) || !ValidUserID(sourceID) {
		return OwnProduct{}, false, ErrNotFound
	}
	if expectedRevision < 0 {
		return OwnProduct{}, false, ErrDraftConflict
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return OwnProduct{}, false, err
	}
	defer tx.Rollback(ctx)
	var platform, site, url, title string
	var price, currency, category, description *string
	var bullets []byte
	err = tx.QueryRow(ctx, `SELECT source_platform,source_site,source_url,title,price::text,currency,category,description,bullet_points
      FROM app.source_products WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, sourceID, owner).
		Scan(&platform, &site, &url, &title, &price, &currency, &category, &description, &bullets)
	if errors.Is(err, pgx.ErrNoRows) {
		return OwnProduct{}, false, ErrNotFound
	}
	if err != nil {
		return OwnProduct{}, false, err
	}

	var existingID string
	var archived bool
	err = tx.QueryRow(ctx, `SELECT id::text,archived_at IS NOT NULL FROM app.own_products WHERE source_product_id=$1::uuid AND owner_user_id=$2::uuid FOR SHARE`, sourceID, owner).Scan(&existingID, &archived)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return OwnProduct{}, false, err
	}
	if existingID != "" {
		if archived {
			return OwnProduct{ID: existingID}, false, ErrProductArchived
		}
		// Older rows may already have an OwnProduct while their group member is
		// still active. An idempotent Promote repairs that lifecycle without
		// changing the approved OwnProduct contents.
		if err = transferProductGroupMembers(ctx, tx, owner, sourceID); err != nil {
			return OwnProduct{}, false, err
		}
		if err = tx.Commit(ctx); err != nil {
			return OwnProduct{}, false, err
		}
		existing, err := s.GetOwnProduct(ctx, owner, existingID)
		return existing, false, err
	}

	var draftTitle, draftDescription, draftNotes string
	var revision int64
	listingPayload := []byte("{}")
	err = tx.QueryRow(ctx, `SELECT title,description,notes,revision,listing_fields FROM app.collection_working_drafts
      WHERE source_product_id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, sourceID, owner).
		Scan(&draftTitle, &draftDescription, &draftNotes, &revision, &listingPayload)
	if errors.Is(err, pgx.ErrNoRows) {
		revision = 0
		err = nil
	}
	if err != nil {
		return OwnProduct{}, false, err
	}
	if revision != expectedRevision {
		return OwnProduct{}, false, ErrDraftConflict
	}
	var pricingFields ListingFields
	if err = json.Unmarshal(listingPayload, &pricingFields); err != nil {
		return OwnProduct{}, false, err
	}
	if err = seedCollectedListingCopy(&pricingFields, listingPayload, platform, site, title, description, bullets, revision, draftTitle, draftDescription); err != nil {
		return OwnProduct{}, false, err
	}
	pricingFields, err = priceListingWithSettings(ctx, tx, owner, pricingFields, pricingFields, false)
	if err != nil {
		return OwnProduct{}, false, err
	}
	listingPayload, err = json.Marshal(pricingFields)
	if err != nil {
		return OwnProduct{}, false, err
	}
	sourceTitle, sourceDescription := title, description
	if revision > 0 {
		title = draftTitle
		description = &draftDescription
		var locale struct {
			Titles LocalizedTitles `json:"titles"`
		}
		if err = json.Unmarshal(listingPayload, &locale); err != nil {
			return OwnProduct{}, false, err
		}
		if pref := locale.Titles.Preferred(); pref != "" {
			title = pref
		}
	}
	// A direct promotion must not fail just because the raw description exceeds
	// the legacy editable column. The independent source snapshot keeps it intact.
	if description == nil || (revision == 0 && utf8.RuneCountInString(*description) > 20000) {
		empty := ""
		description = &empty
	}
	if strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > 500 {
		return OwnProduct{}, false, errors.New("invalid source title")
	}

	var images, variants []byte
	err = tx.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(jsonb_build_object('url',image_url,'type',image_type)
      ORDER BY CASE WHEN image_type='main' THEN 0 ELSE 1 END,image_order,id),'[]'::jsonb)
      FROM app.source_product_images WHERE source_product_id=$1::uuid AND variant_id IS NULL`, sourceID).Scan(&images)
	if err != nil {
		return OwnProduct{}, false, err
	}
	err = tx.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(jsonb_build_object(
      'attributes',v.attributes,'price',v.price::text,'currency',v.currency,'source_child_id',v.source_child_id,'source_child_id_provenance',v.source_child_id_provenance,
      'image_urls',COALESCE((SELECT jsonb_agg(i.image_url ORDER BY i.image_order,i.id)
       FROM app.source_product_images i WHERE i.variant_id=v.id),'[]'::jsonb)
     ) ORDER BY v.sort_order,v.id),'[]'::jsonb)
     FROM app.source_product_variants v WHERE v.source_product_id=$1::uuid`, sourceID).Scan(&variants)
	if err != nil {
		return OwnProduct{}, false, err
	}

	var productID string
	err = tx.QueryRow(ctx, `INSERT INTO app.own_products
    (owner_user_id,source_product_id,source_platform,source_site,source_url,source_title,
     title,description,notes,price,currency,category,bullet_points,images,variants,listing_fields,collected_source_materials)
    VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8,$9,$10::numeric,$11,$12,$13::jsonb,$14::jsonb,$15::jsonb,$16::jsonb,
      jsonb_build_object('description',$17::text,'bullet_points',$13::jsonb))
    RETURNING id::text`, owner, sourceID, platform, site, url, sourceTitle, title, *description, draftNotes,
		price, currency, category, string(bullets), string(images), string(variants), string(listingPayload), sourceDescription).Scan(&productID)
	if err != nil {
		return OwnProduct{}, false, err
	}
	if err = transferProductGroupMembers(ctx, tx, owner, sourceID); err != nil {
		return OwnProduct{}, false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return OwnProduct{}, false, err
	}
	result, err := s.GetOwnProduct(ctx, owner, productID)
	if err != nil {
		return OwnProduct{ID: productID}, true, fmt.Errorf("%w: %v", ErrReadback, err)
	}
	return result, true, nil
}

func (s *Store) UpdateOwnProduct(ctx context.Context, owner, id string, in OwnProductEdit) (OwnProduct, error) {
	if !ValidUserID(owner) || !ValidUserID(id) {
		return OwnProduct{}, ErrNotFound
	}
	if err := in.Validate(); err != nil {
		return OwnProduct{}, err
	}
	var listingValue any
	if in.ListingFields != nil {
		current, err := s.GetOwnProduct(ctx, owner, id)
		if err != nil {
			return OwnProduct{}, err
		}
		if current.Archived || current.Revision != in.ExpectedRevision {
			return OwnProduct{}, ErrDraftConflict
		}
		next, err := in.ListingFields.prepareForSave(current.ListingFields)
		if err != nil {
			return OwnProduct{}, err
		}
		if text := next.Titles.Preferred(); text != "" {
			in.Title = text
		} else if strings.TrimSpace(in.Title) == "" {
			// Keep the existing display label; do not fill publication titles.
			in.Title = current.Title
		}
		priced, err := priceListingWithSettings(ctx, s.DB, owner, *next, current.ListingFields, true)
		if err != nil {
			return OwnProduct{}, err
		}
		raw, err := json.Marshal(priced)
		if err != nil {
			return OwnProduct{}, err
		}
		listingValue = string(raw)
	}
	var revision int64
	err := s.DB.QueryRow(ctx, `UPDATE app.own_products
    SET title=$3,description=$4,notes=$5,
      listing_fields=COALESCE(
        jsonb_strip_nulls(jsonb_build_object(
          'category_attributes',listing_fields->'category_attributes',
          'descriptions',listing_fields->'descriptions',
          'description_translation',listing_fields->'description_translation',
          'target_net_proceeds_usd',listing_fields->'target_net_proceeds_usd',
          'variants',listing_fields->'variants')) || $7::jsonb,
        listing_fields),
      revision=revision+1,updated_at=now()
    WHERE id=$1::uuid AND owner_user_id=$2::uuid AND archived_at IS NULL AND revision=$6 RETURNING revision`,
		id, owner, in.Title, in.Description, in.Notes, in.ExpectedRevision, listingValue).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		e := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.own_products WHERE id=$1::uuid AND owner_user_id=$2::uuid)`,
			id, owner).Scan(&exists)
		if e != nil {
			return OwnProduct{}, e
		}
		if exists {
			return OwnProduct{}, ErrDraftConflict
		}
		return OwnProduct{}, ErrNotFound
	}
	if err != nil {
		return OwnProduct{}, err
	}
	p, err := s.GetOwnProduct(ctx, owner, id)
	if err != nil {
		return OwnProduct{ID: id, Revision: revision}, fmt.Errorf("%w: %v", ErrReadback, err)
	}
	return p, nil
}
