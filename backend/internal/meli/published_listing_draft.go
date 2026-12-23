package meli

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/jackc/pgx/v5"
)

type PublishedListingDraftResult struct {
	ProductID string `json:"product_id"`
	Created   bool   `json:"created"`
}

// ImportPublishedListingDraft only reads the persisted, authorized site snapshot.
// It never contacts the platform, reads Worker policy or modifies the source.
func (s *Service) ImportPublishedListingDraft(ctx context.Context, owner, store string, scope ListingScope, item string) (PublishedListingDraftResult, error) {
	if !validUUID(owner) || !validUUID(store) || !listingID.MatchString(item) || scope.Site == "CBT" || scope.Site != item[:3] || scope.Logistic == "" || len(scope.Logistic) > 80 {
		return PublishedListingDraftResult{}, ErrListingIdentity
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return PublishedListingDraftResult{}, err
	}
	defer tx.Rollback(ctx)
	// Serialize source imports with settings changes and each other. All work is
	// local; the store row lock is never held over an upstream request.
	var found string
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR UPDATE`, owner, store).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return PublishedListingDraftResult{}, ErrStoreNotFound
	}
	if err != nil {
		return PublishedListingDraftResult{}, err
	}
	store = found // canonical UUID prevents case-variant source keys
	row, child, err := listingScopeFromReader(ctx, tx, owner, store, scope)
	if err != nil {
		return PublishedListingDraftResult{}, err
	}
	if !sellerID.MatchString(row.sellerID) || !sellerID.MatchString(child) {
		return PublishedListingDraftResult{}, ErrListingIdentity
	}
	if err = checkLockedStoreAction(ctx, tx, owner, store, storeSafeRead, false); err != nil {
		return PublishedListingDraftResult{}, err
	}
	var raw json.RawMessage
	var synced, unavailable *time.Time
	var parentCategory *string
	err = tx.QueryRow(ctx, `SELECT item.details,sync.synced_at,item.detail_unavailable_at,
 (SELECT parent.details->>'category_id' FROM app.meli_published_listings parent
 WHERE parent.store_id=item.store_id AND parent.site_id='CBT' AND parent.logistic_type=''
 AND parent.detail_unavailable_at IS NULL AND parent.details->>'partial'='false'
 AND parent.details->>'seller_id'=$6 AND parent.details->>'id'=parent.listing_id
 AND parent.details->>'site_id'='CBT'
 AND (COALESCE(item.details->>'cbt_item_id','')='' OR COALESCE(item.details->>'parent_item_id','')='' OR item.details->>'cbt_item_id'=item.details->>'parent_item_id')
 AND parent.listing_id=COALESCE(
 CASE WHEN item.details->>'cbt_item_id' ~ '^CBT[0-9]{1,30}$' THEN item.details->>'cbt_item_id' END,
 CASE WHEN item.details->>'parent_item_id' ~ '^CBT[0-9]{1,30}$' THEN item.details->>'parent_item_id' END))
 FROM app.meli_published_listings item LEFT JOIN app.meli_listing_syncs sync
 ON (sync.store_id,sync.site_id,sync.logistic_type,sync.seller_id)=(item.store_id,item.site_id,item.logistic_type,$5)
 WHERE (item.store_id,item.site_id,item.logistic_type,item.listing_id)=($1::uuid,$2,$3,$4)
 AND item.details->>'seller_id'=$5 FOR SHARE OF item`,
		store, scope.Site, scope.Logistic, item, child, row.sellerID).Scan(&raw, &synced, &unavailable, &parentCategory)
	if errors.Is(err, pgx.ErrNoRows) {
		return PublishedListingDraftResult{}, ErrListingDescriptionMissing
	}
	if err != nil {
		return PublishedListingDraftResult{}, err
	}
	var d listingDetail
	if json.Unmarshal(raw, &d) != nil || d.ID != item || d.Site != scope.Site || d.Seller.String() != child ||
		(d.Logistic != "" && d.Logistic != scope.Logistic) {
		return PublishedListingDraftResult{}, ErrListingIdentity
	}
	source := collections.PublishedListingSource{StoreID: store, SiteID: scope.Site, LogisticType: scope.Logistic, MerchantID: row.sellerID, SellerID: child, ListingID: item,
		SyncedAt: synced, Partial: d.Partial || unavailable != nil}
	var prior string
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.own_products WHERE owner_user_id=$1::uuid AND published_listing_source IS NOT NULL
 AND published_listing_source->>'store_id'=$2 AND published_listing_source->>'site_id'=$3
 AND published_listing_source->>'logistic_type'=$4 AND published_listing_source->>'merchant_id'=$5
 AND published_listing_source->>'seller_id'=$6 AND published_listing_source->>'listing_id'=$7`, owner, store, scope.Site, scope.Logistic, row.sellerID, child, item).Scan(&prior)
	if err == nil {
		return PublishedListingDraftResult{ProductID: prior}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return PublishedListingDraftResult{}, err
	}
	product := projectPublishedListingDraft(d, raw, source, parentCategory)
	result, err := collections.InsertPublishedListingDraft(ctx, tx, owner, product)
	if err != nil {
		return PublishedListingDraftResult{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return PublishedListingDraftResult{}, err
	}
	return PublishedListingDraftResult{ProductID: result.ID, Created: true}, nil
}

// Unknown fields stay empty. Existing publication validation owns required
// target attributes, locale, images, price and category checks.
func projectPublishedListingDraft(d listingDetail, raw json.RawMessage, source collections.PublishedListingSource, parentCategory *string) collections.OwnProduct {
	text := func(p *string, max int) string {
		if p != nil && utf8.RuneCountInString(*p) <= max {
			return strings.TrimSpace(*p)
		}
		return ""
	}
	missing := func(name string) {
		if !slices.Contains(source.Missing, name) {
			source.Missing = append(source.Missing, name)
		}
	}
	source.Missing = []string{}
	source.SourceImages = []string{}
	source.SourceCategory = text(d.Category, 60)
	source.LastUpdated = text(d.LastUpdated, 100)
	var price json.Number
	if json.Unmarshal(d.Price, &price) == nil && len(price.String()) <= 60 {
		source.SourcePrice = price.String()
	}
	var currency string
	if json.Unmarshal(d.Currency, &currency) == nil && len(currency) == 3 {
		source.SourceCurrency = currency
	}
	var stock int
	if string(d.Stock) != "null" && json.Unmarshal(d.Stock, &stock) == nil && stock >= 0 {
		source.SourceStock = &stock
	}
	title := text(d.Title, 500)
	label := title
	if label == "" {
		label = d.ID
		missing("title")
	}
	var extra struct {
		Description string `json:"description"`
		Permalink   string `json:"permalink"`
	}
	_ = json.Unmarshal(raw, &extra)
	description := extra.Description
	if description == "" || utf8.RuneCountInString(description) > 20000 || !collections.IsPlainListingText(description) {
		description = ""
		missing("description")
	} else {
		source.SourceDescription = description
		missing("description_language")
	}
	permalink := extra.Permalink
	if !validImportPermalink(source.SiteID, permalink) {
		permalink = ""
	}
	f := collections.ListingFields{BulletPoints: []string{}, Attributes: []collections.ListingAttribute{}}
	if parentCategory != nil && cbtCategoryID.MatchString(*parentCategory) {
		f.CategoryID = *parentCategory
	} else {
		missing("category")
	}
	// The ordinary site title and description have no explicit language
	// evidence in this snapshot. Preserve raw text for review, not guessed locales.
	if title != "" {
		missing("title_language")
	}
	var sku string
	if json.Unmarshal(d.SKU, &sku) == nil && utf8.RuneCountInString(sku) <= 120 {
		f.SellerSKU = sku
	}
	attrs, err := importProductAttributes(d.Attributes)
	if err != nil || len(attrs) == 0 {
		missing("attributes")
	}
	if err == nil {
		for _, a := range attrs {
			if a.Multi != "" || a.Value == "" || utf8.RuneCountInString(a.ID) > 120 || utf8.RuneCountInString(a.Value) > 500 || len(f.Attributes) >= 60 {
				missing("attributes")
				continue
			}
			switch a.ID {
			case "BRAND":
				if utf8.RuneCountInString(a.Value) <= 120 {
					f.Brand = a.Value
				}
			case "MODEL":
				if utf8.RuneCountInString(a.Value) <= 120 {
					f.Model = a.Value
				}
			case "SELLER_SKU":
				if f.SellerSKU == "" && utf8.RuneCountInString(a.Value) <= 120 {
					f.SellerSKU = a.Value
				}
			case "GTIN":
				if validImportGTIN(a.Value) {
					f.GTIN = a.Value
				}
			}
			// Site category values are descriptive only, never official target value IDs.
			f.Attributes = append(f.Attributes, collections.ListingAttribute{Name: a.ID, Value: a.Value})
		}
	}
	pictures, err := decodeImportPictures(d.Pictures)
	if err == nil {
		for _, p := range pictures {
			if u := importPictureURL(p); u != "" && !slices.Contains(source.SourceImages, u) && len(source.SourceImages) < 60 {
				source.SourceImages = append(source.SourceImages, u)
			}
		}
	}
	if len(source.SourceImages) == 0 {
		missing("pictures")
	} else {
		missing("independent_images")
	}
	var variants []struct {
		ID         json.Number     `json:"id"`
		SKU        *string         `json:"seller_custom_field"`
		Attributes json.RawMessage `json:"attributes"`
		Options    json.RawMessage `json:"attribute_combinations"`
	}
	rows := []collections.ListingVariant{}
	legacy := []collections.Variant{}
	packageRows := []importConversionVariant{}
	if json.Unmarshal(d.Variations, &variants) != nil || variants == nil || len(variants) > 100 {
		missing("variants")
	} else {
		ids := map[string]bool{}
		for _, v := range variants {
			if !sellerID.MatchString(v.ID.String()) || ids[v.ID.String()] {
				missing("variants")
				continue
			}
			ids[v.ID.String()] = true
			a, err1 := importProductAttributes(v.Attributes)
			b, err2 := importProductAttributes(v.Options)
			if err1 != nil || err2 != nil {
				missing("variants")
				continue
			}
			fields, err := mergeImportProductAttributes(a, b)
			if err != nil {
				missing("variants")
				continue
			}
			packageRows = append(packageRows, importConversionVariant{attrs: fields})
			if len(fields) > 13 {
				missing("variants")
				continue
			}
			local := map[string]string{}
			rowSKU := text(v.SKU, 120)
			for key, val := range fields {
				if isPackagePublicationAttribute(key) {
					continue
				}
				if key == "SELLER_SKU" {
					if rowSKU == "" && utf8.RuneCountInString(val.Value) <= 120 {
						rowSKU = val.Value
					}
					continue
				}
				if val.Value == "" || val.Multi != "" || len(key) > 80 || utf8.RuneCountInString(val.Value) > 200 {
					missing("variants")
					continue
				}
				local[key] = val.Value
			}
			if len(local) > 12 {
				missing("variants")
				continue
			}
			rows = append(rows, collections.ListingVariant{SellerSKU: rowSKU, Attributes: local, ImageURLs: []string{}})
			legacy = append(legacy, collections.Variant{Attributes: local, ImageURLs: []string{}})
		}
	}
	// Reuse exact unit conversion; conflicting or incomplete variant evidence
	// leaves the common package inputs for the merchant to verify.
	var pkg collections.ListingFields
	if variants != nil && len(packageRows) == len(variants) && applyImportPackageFields(&pkg, attrs, packageRows) == nil && pkg.ValidateDraft() == nil {
		f.WeightG, f.LengthCM, f.WidthCM, f.HeightCM = pkg.WeightG, pkg.LengthCM, pkg.WidthCM, pkg.HeightCM
	}
	if f.WeightG == "" || f.LengthCM == "" || f.WidthCM == "" || f.HeightCM == "" {
		missing("package")
	}
	f.Variants = &rows
	var category *string
	if f.CategoryID != "" {
		category = &f.CategoryID
	}
	return collections.OwnProduct{SourcePlatform: "mercadolibre", SourceSite: source.SiteID, SourceURL: permalink, SourceTitle: title,
		Title: label, Description: description, Category: category, BulletPoints: []string{}, Images: []collections.Image{}, Variants: legacy, ListingFields: f, PublishedListingSource: &source}
}
