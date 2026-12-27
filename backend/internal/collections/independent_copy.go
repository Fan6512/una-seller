package collections

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// ErrIndependentCopyInvalid identifies deterministic draft validation errors.
var ErrIndependentCopyInvalid = errors.New("invalid independent product copy")

// PublishedListingSource retains only the observed source facts and exact scope.
// It is immutable through normal product draft edits.
type PublishedListingSource struct {
	StoreID           string     `json:"store_id"`
	StoreName         string     `json:"store_name,omitempty"` // Current owner-scoped display label, populated only on read.
	SiteID            string     `json:"site_id"`
	LogisticType      string     `json:"logistic_type"`
	MerchantID        string     `json:"merchant_id"`
	SellerID          string     `json:"seller_id"`
	ListingID         string     `json:"listing_id"`
	SourceDescription string     `json:"source_description,omitempty"`
	SourceCategory    string     `json:"source_category,omitempty"`
	SourcePrice       string     `json:"source_price,omitempty"`
	SourceCurrency    string     `json:"source_currency,omitempty"`
	SourceStock       *int       `json:"source_stock,omitempty"`
	SourceImages      []string   `json:"source_images"`
	OfficialReads     int        `json:"official_reads"`
	EnrichedAt        *time.Time `json:"enriched_at"`
	SelectedUPOnly    bool       `json:"selected_up_only"`
	SyncedAt          *time.Time `json:"synced_at"`
	LastUpdated       string     `json:"last_updated,omitempty"`
	Partial           bool       `json:"partial"`
	Missing           []string   `json:"missing"`
}

// InsertIndependentCopy writes only an independent draft inside the caller transaction.
// The caller owns the task result and asset handoff.
func InsertIndependentCopy(ctx context.Context, tx pgx.Tx, owner string, p OwnProduct) (OwnProduct, error) {
	if p.PublishedListingSource != nil {
		return OwnProduct{}, ErrIndependentCopyInvalid
	}
	return insertIndependentDraft(ctx, tx, owner, p)
}

// InsertPublishedListingDraft uses the same local product/SKU identity and
// pricing preparation as copy tasks. Verified URL candidates are editable in
// the normal gallery, never independent assets or approved platform image IDs.
func InsertPublishedListingDraft(ctx context.Context, tx pgx.Tx, owner string, p OwnProduct) (OwnProduct, error) {
	source := p.PublishedListingSource
	if source == nil || !ValidUserID(source.StoreID) || source.SiteID == "" || source.LogisticType == "" ||
		source.MerchantID == "" || source.SellerID == "" || source.ListingID == "" || p.SourceSite != source.SiteID {
		return OwnProduct{}, ErrIndependentCopyInvalid
	}
	return insertIndependentDraft(ctx, tx, owner, p)
}

func insertIndependentDraft(ctx context.Context, tx pgx.Tx, owner string, p OwnProduct) (OwnProduct, error) {
	if !ValidUserID(owner) || p.ID != "" || p.ProductNumber != "" || p.Archived || p.SourceProductID != nil || p.Revision != 0 ||
		!p.CreatedAt.IsZero() || !p.UpdatedAt.IsZero() || p.Price != nil || p.Currency != nil ||
		p.SourcePlatform != "mercadolibre" || (p.PublishedListingSource == nil && strings.TrimSpace(p.SourceURL) == "") ||
		strings.TrimSpace(p.Title) == "" || utf8.RuneCountInString(p.Title) > 500 ||
		utf8.RuneCountInString(p.Description) > 20000 || !IsPlainListingText(p.Description) ||
		p.Notes != "" || (p.PublishedListingSource == nil && (len(p.Images) != 0 || p.ListingFields.Images != nil)) {
		return OwnProduct{}, ErrIndependentCopyInvalid
	}
	f := p.ListingFields
	if source := p.PublishedListingSource; source != nil {
		if f.Images == nil || !slices.Equal(p.Images, *f.Images) {
			return OwnProduct{}, ErrIndependentCopyInvalid
		}
		for _, image := range p.Images {
			if !slices.Contains(source.SourceImages, image.URL) {
				return OwnProduct{}, ErrIndependentCopyInvalid
			}
		}
	}
	if f.Variants == nil || len(*f.Variants) != len(p.Variants) || f.VariantIdentityVersion != 0 ||
		f.Pricing != nil || f.PurchasePrice != "" || f.PurchaseCurrency != "" || f.TargetNetProceedsUSD != nil ||
		f.AvailableQuantity != nil || f.DescriptionTranslation != nil {
		return OwnProduct{}, ErrIndependentCopyInvalid
	}
	for i, v := range *f.Variants {
		if source := p.PublishedListingSource; source != nil {
			if !slices.Equal(v.ImageURLs, p.Variants[i].ImageURLs) {
				return OwnProduct{}, ErrIndependentCopyInvalid
			}
			for _, u := range v.ImageURLs {
				if !slices.Contains(source.SourceImages, u) {
					return OwnProduct{}, ErrIndependentCopyInvalid
				}
			}
		}
		if v.VariantID != "" || v.Price != "" || v.Currency != "" || v.Pricing != nil ||
			v.PurchaseCostCNY != nil || v.TargetNetProceedsUSD != nil || v.AvailableQuantity != nil ||
			(p.PublishedListingSource == nil && (len(v.ImageURLs) != 0 || len(p.Variants[i].ImageURLs) != 0)) ||
			p.Variants[i].Price != nil || p.Variants[i].Currency != nil {
			return OwnProduct{}, ErrIndependentCopyInvalid
		}
	}
	if err := f.Validate(); err != nil {
		return OwnProduct{}, errors.Join(ErrIndependentCopyInvalid, err)
	}
	f.VariantIdentityVersion = 1
	// Inventory is a local default, not the source listing quantity.
	quantity := 99
	f.AvailableQuantity = &quantity
	rows := append([]ListingVariant{}, (*f.Variants)...)
	for i := range rows {
		rows[i].AvailableQuantity = &quantity
	}
	f.Variants = &rows
	prepared, err := f.prepareForSave(ListingFields{})
	if err != nil {
		return OwnProduct{}, err
	}
	f, err = priceListingWithSettings(ctx, tx, owner, *prepared, ListingFields{}, false)
	if err != nil {
		return OwnProduct{}, err
	}
	if err := f.Validate(); err != nil {
		return OwnProduct{}, errors.Join(ErrIndependentCopyInvalid, err)
	}
	if len(*f.Variants) == 0 {
		rows := []ListingVariant{}
		f.Variants = &rows
	}
	p.ListingFields = f
	bullets, err := json.Marshal(p.BulletPoints)
	if err != nil {
		return OwnProduct{}, err
	}
	variants, err := json.Marshal(p.Variants)
	if err != nil {
		return OwnProduct{}, err
	}
	images := p.Images
	if images == nil {
		images = []Image{}
	}
	imageJSON, err := json.Marshal(images)
	if err != nil {
		return OwnProduct{}, err
	}
	fields, err := json.Marshal(f)
	if err != nil {
		return OwnProduct{}, err
	}
	var sourceJSON any
	if p.PublishedListingSource != nil {
		raw, err := json.Marshal(p.PublishedListingSource)
		if err != nil {
			return OwnProduct{}, err
		}
		sourceJSON = string(raw)
	}
	err = tx.QueryRow(ctx, `INSERT INTO app.own_products
 (owner_user_id,source_platform,source_site,source_url,source_title,title,description,category,bullet_points,variants,listing_fields,published_listing_source,images)
 VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10::jsonb,$11::jsonb,$12::jsonb,$13::jsonb)
 RETURNING id::text,product_number::text,revision,created_at,updated_at`, owner, p.SourcePlatform, p.SourceSite, p.SourceURL, p.SourceTitle, p.Title, p.Description, p.Category,
		string(bullets), string(variants), string(fields), sourceJSON, string(imageJSON)).Scan(&p.ID, &p.ProductNumber, &p.Revision, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return OwnProduct{}, err
	}
	return p, nil
}
