package collections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/dbdiagnostic"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct{ DB *pgxpool.Pool }

var ErrNotFound = errors.New("collection not found")
var ErrReadback = errors.New("collection committed, but readback failed")

// Delete removes only a source collection owned by the verified user. Existing
// foreign keys cascade to its images and variants; published/own products are separate.
func (s *Store) Delete(ctx context.Context, owner, id string) error {
	if !ValidUserID(owner) || !ValidUserID(id) {
		return ErrNotFound
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var sourceID string
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.source_products
		WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, id, owner).Scan(&sourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	rows, err := tx.Query(ctx, `SELECT DISTINCT group_id::text
		FROM app.product_group_members
		WHERE owner_user_id=$1::uuid AND source_product_id=$2::uuid AND lifecycle='active'
		ORDER BY group_id`, owner, id)
	if err != nil {
		return err
	}
	groupIDs := make([]string, 0)
	for rows.Next() {
		var groupID string
		if err = rows.Scan(&groupID); err != nil {
			rows.Close()
			return err
		}
		groupIDs = append(groupIDs, groupID)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}

	tag, err := tx.Exec(ctx, `DELETE FROM app.source_products
		WHERE id=$1::uuid AND owner_user_id=$2::uuid`, id, owner)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// FK triggers mark active collection members unavailable and invalidate their
	// facts version. Transferred/removed rows remain history. Recompute the digest
	// against the remaining active sources.
	for _, groupID := range groupIDs {
		digest, digestErr := productGroupInputDigest(ctx, tx, owner, groupID)
		if errors.Is(digestErr, ErrNotFound) {
			continue
		}
		if digestErr != nil {
			return digestErr
		}
		if _, err = tx.Exec(ctx, `UPDATE app.product_groups SET input_digest=$3
			WHERE id=$1::uuid AND owner_user_id=$2::uuid`, groupID, owner, digest); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Save is a single transaction. The unique key and row lock serialize recaptures.
// A partial recapture merges known values only, never deleting previously saved subitems.
func (s *Store) Save(ctx context.Context, owner string, in Input) (Product, bool, error) {
	norm, err := in.Validate()
	if err != nil {
		return Product{}, false, err
	}
	if !ValidUserID(owner) {
		return Product{}, false, errors.New("invalid configured owner")
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Product{}, false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO app.users(id) VALUES ($1) ON CONFLICT DO NOTHING`, owner); err != nil {
		return Product{}, false, err
	}
	// Serialize canonical listing aliases even before their first insert. Older
	// stored slug URLs remain intact; an ambiguous historical match is not merged.
	if in.Platform == "mercadolibre" {
		u, _ := url.Parse(in.SourceURL) // already validated above
		if identity := directMeliItemURL(in.Site, strings.ToLower(u.Hostname()), u.Path); identity != "" {
			if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, owner+"|"+in.Platform+"|"+in.Site+"|"+identity); err != nil {
				return Product{}, false, err
			}
			// The old normalizer collapsed subdomains and retained escaped paths.
			// Match literal or percent-encoded item tokens, then independently
			// verify the original source URL before reusing any row.
			item := identity[strings.LastIndex(identity, "/")+1:]
			pattern := "^" + regexp.QuoteMeta(strings.TrimSuffix(identity, item))
			for _, ch := range []byte(item) {
				pattern += "(" + regexp.QuoteMeta(string(ch)) + "|" + fmt.Sprintf("%%%02X", ch) + ")"
			}
			pattern += "((-|%2D)[^/]*)?(/|%2F)*$"
			rows, queryErr := tx.Query(ctx, `SELECT normalized_url,source_url FROM app.source_products
				WHERE owner_user_id=$1 AND source_platform=$2 AND source_site=$3 AND normalized_url ~* $4
				ORDER BY id LIMIT 2 FOR UPDATE`, owner, in.Platform, in.Site, pattern)
			if queryErr != nil {
				return Product{}, false, queryErr
			}
			matches := []string{}
			for rows.Next() {
				var matched, raw string
				if err = rows.Scan(&matched, &raw); err != nil {
					rows.Close()
					return Product{}, false, err
				}
				verified, verifyErr := normalizedURL(in.Platform, in.Site, raw)
				if verifyErr != nil || verified != identity {
					rows.Close()
					return Product{}, false, errors.New("historical source identity unverified; manual review required")
				}
				matches = append(matches, matched)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return Product{}, false, err
			}
			if len(matches) > 1 {
				return Product{}, false, errors.New("multiple existing source records for this item; manual review required")
			}
			if len(matches) == 1 {
				norm = matches[0]
			}
		}
	}
	var id, title string
	var existingStatus string
	var groupIDs []string
	err = tx.QueryRow(ctx, `SELECT p.id::text,p.title,p.collection_status,
		COALESCE((SELECT array_agg(m.group_id::text ORDER BY m.group_id)
			FROM app.product_group_members m
			WHERE m.owner_user_id=p.owner_user_id AND m.source_product_id=p.id
			  AND m.lifecycle='active'),ARRAY[]::text[])
		FROM app.source_products p
		WHERE p.owner_user_id=$1 AND p.source_platform=$2 AND p.source_site=$3 AND p.normalized_url=$4
		FOR UPDATE OF p`, owner, in.Platform, in.Site, norm).Scan(&id, &title, &existingStatus, &groupIDs)
	created := false
	if errors.Is(err, pgx.ErrNoRows) {
		title, err = validateTitle(in, "")
		if err != nil {
			return Product{}, false, err
		}
		err = tx.QueryRow(ctx, `INSERT INTO app.source_products(owner_user_id,source_platform,source_site,source_url,normalized_url,title,collection_status) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING RETURNING id::text`, owner, in.Platform, in.Site, in.SourceURL, norm, title, in.Status).Scan(&id)
		if err == nil {
			created = true
			existingStatus = in.Status
		}
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `SELECT p.id::text,p.title,p.collection_status,
				COALESCE((SELECT array_agg(m.group_id::text ORDER BY m.group_id)
					FROM app.product_group_members m
					WHERE m.owner_user_id=p.owner_user_id AND m.source_product_id=p.id
					  AND m.lifecycle='active'),ARRAY[]::text[])
				FROM app.source_products p
				WHERE p.owner_user_id=$1 AND p.source_platform=$2 AND p.source_site=$3 AND p.normalized_url=$4
				FOR UPDATE OF p`, owner, in.Platform, in.Site, norm).Scan(&id, &title, &existingStatus, &groupIDs)
		}
	}
	if err != nil {
		return Product{}, false, err
	}
	title, err = validateTitle(in, title)
	if err != nil {
		return Product{}, false, err
	}
	partial := in.Status == "partial" || len(in.MissingFields) > 0 || (in.PageState != "" && in.PageState != "normal")
	var oldPrice, oldCurrency, oldCategory, oldDescription *string
	var oldBullets []byte
	if err = tx.QueryRow(ctx, `SELECT price::text,currency,category,description,bullet_points FROM app.source_products WHERE id=$1`, id).Scan(&oldPrice, &oldCurrency, &oldCategory, &oldDescription, &oldBullets); err != nil {
		return Product{}, false, err
	}
	price := nullable(in.Price, oldPrice)
	currency := nullable(in.Currency, oldCurrency)
	category := nullable(in.Category, oldCategory)
	description := nullable(in.Description, oldDescription)
	bullets := oldBullets
	if in.BulletPoints.Present && !in.BulletPoints.Null {
		known := []string{}
		seen := make(map[string]bool)
		points := in.BulletPoints.Value
		if partial {
			var previous []string
			if err = json.Unmarshal(oldBullets, &previous); err != nil {
				return Product{}, false, err
			}
			points = append(previous, points...)
		}
		for _, point := range points {
			if point = strings.TrimSpace(point); point != "" && !seen[point] {
				known = append(known, point)
				seen[point] = true
			}
		}
		if len(known) > 50 {
			return Product{}, false, errors.New("combined source bullet points exceed limit; manual review required")
		}
		if len(known) > 0 {
			bullets, _ = json.Marshal(known)
		}
	}
	status := in.Status
	if partial {
		status = "partial"
		if !created && existingStatus == "complete" {
			status = "complete"
		}
	}
	warnings := append(append([]string{}, in.Warnings...), in.MissingFields...)
	if warnings == nil {
		warnings = []string{}
	}
	warningsJSON, _ := json.Marshal(warnings)
	_, err = tx.Exec(ctx, `UPDATE app.source_products SET source_url=$2,title=$3,price=$4,currency=$5,category=$6,description=$7,bullet_points=$8,collection_status=$9,collection_warnings=$10,last_collected_at=now() WHERE id=$1`, id, in.SourceURL, title, price, currency, category, description, bullets, status, warningsJSON)
	if err != nil {
		return Product{}, false, err
	}
	if in.Images.Present && !in.Images.Null && len(in.Images.Value) > 0 {
		if !partial {
			if _, err = tx.Exec(ctx, `DELETE FROM app.source_product_images WHERE source_product_id=$1 AND variant_id IS NULL`, id); err != nil {
				return Product{}, false, err
			}
		}
		if err = insertCollectionImages(ctx, tx, id, in.Images.Value, partial); err != nil {
			return Product{}, false, err
		}
	}
	if in.Variants.Present && !in.Variants.Null && len(in.Variants.Value) > 0 {
		// Check old identities before complete recapture can delete a conflicting row.
		for _, v := range in.Variants.Value {
			if v.SourceChildID == nil {
				continue
			}
			key, _ := json.Marshal(v.Attributes)
			var conflict bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.source_product_variants WHERE source_product_id=$1 AND source_child_id IS NOT NULL
				AND ((variant_key=$2 AND source_child_id<>$3) OR (variant_key<>$2 AND source_child_id=$3)))`, id, string(key), *v.SourceChildID).Scan(&conflict); err != nil {
				return Product{}, false, err
			}
			if conflict {
				return Product{}, false, errors.New("source child identity conflict; manual review required")
			}
		}
		if !partial {
			keys := make([]string, 0, len(in.Variants.Value))
			for _, v := range in.Variants.Value {
				key, _ := json.Marshal(v.Attributes)
				keys = append(keys, string(key))
			}
			if _, err = tx.Exec(ctx, `DELETE FROM app.source_product_variants WHERE source_product_id=$1 AND source_child_id IS NULL AND NOT (variant_key=ANY($2::text[]))`, id, keys); err != nil {
				return Product{}, false, err
			}
		}
		variantImageIDs := []string{}
		variantImageURLs := []string{}
		for i, v := range in.Variants.Value {
			key, _ := json.Marshal(v.Attributes)
			var variantID string
			var oldVPrice, oldVCurrency, oldChild, oldProvenance *string
			err = tx.QueryRow(ctx, `SELECT id::text,price::text,currency,source_child_id,source_child_id_provenance FROM app.source_product_variants WHERE source_product_id=$1 AND variant_key=$2`, id, string(key)).Scan(&variantID, &oldVPrice, &oldVCurrency, &oldChild, &oldProvenance)
			if errors.Is(err, pgx.ErrNoRows) {
				variantID = ""
			} else if err != nil {
				return Product{}, false, err
			}
			// Never accept a price or image from a capture lacking child identity when
			// the stored variant already has verified child-specific evidence.
			if oldChild != nil && v.SourceChildID == nil {
				continue
			}
			if oldChild == nil && v.SourceChildID != nil {
				// Identity adoption must not discard or certify previous unverified
				// observations. Require explicit replacement for each observed field.
				if (oldVPrice != nil || oldVCurrency != nil) && (!v.Price.Present || v.Price.Null || !v.Currency.Present || v.Currency.Null || v.Currency.Value != "USD") {
					return Product{}, false, errors.New("source child adoption requires explicit replacement price and currency")
				}
				if variantID != "" {
					var haveImages bool
					if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.source_product_images WHERE source_product_id=$1 AND variant_id=$2)`, id, variantID).Scan(&haveImages); err != nil {
						return Product{}, false, err
					}
					if haveImages && (!v.ImageURLs.Present || v.ImageURLs.Null || len(v.ImageURLs.Value) == 0) {
						return Product{}, false, errors.New("source child adoption requires explicit replacement images")
					}
					if _, err = tx.Exec(ctx, `DELETE FROM app.source_product_images WHERE source_product_id=$1 AND variant_id=$2`, id, variantID); err != nil {
						return Product{}, false, err
					}
				}
				oldVPrice, oldVCurrency = nil, nil
			}
			vPrice := nullable(v.Price, oldVPrice)
			vCurrency := nullable(v.Currency, oldVCurrency)
			if v.SourceChildID != nil {
				// Missing or null price preserves only the same identity's explicit amount.
				if !v.Price.Present || v.Price.Null {
					vPrice, vCurrency = oldVPrice, oldVCurrency
				}
			}
			if variantID == "" {
				order := i
				if partial {
					if err = tx.QueryRow(ctx, `SELECT COALESCE(MAX(sort_order),-1)+1 FROM app.source_product_variants WHERE source_product_id=$1`, id).Scan(&order); err != nil {
						return Product{}, false, err
					}
				}
				err = tx.QueryRow(ctx, `INSERT INTO app.source_product_variants(source_product_id,variant_key,attributes,price,currency,sort_order,source_child_id,source_child_id_provenance) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id::text`, id, string(key), key, vPrice, vCurrency, order, v.SourceChildID, v.SourceChildIDProvenance).Scan(&variantID)
			} else {
				_, err = tx.Exec(ctx, `UPDATE app.source_product_variants SET price=$2,currency=$3,sort_order=CASE WHEN $4::boolean THEN sort_order ELSE $5::integer END,source_child_id=$6,source_child_id_provenance=$7 WHERE id=$1`, variantID, vPrice, vCurrency, partial, i, v.SourceChildID, v.SourceChildIDProvenance)
			}
			if err != nil {
				return Product{}, false, err
			}
			if v.ImageURLs.Present && !v.ImageURLs.Null && len(v.ImageURLs.Value) > 0 {
				for _, imageURL := range v.ImageURLs.Value {
					variantImageIDs = append(variantImageIDs, variantID)
					variantImageURLs = append(variantImageURLs, imageURL)
				}
			}
		}
		if !partial && !created && len(variantImageIDs) > 0 {
			if _, err = tx.Exec(ctx, `DELETE FROM app.source_product_images WHERE source_product_id=$1 AND variant_id IN (SELECT unnest($2::text[])::uuid)`, id, variantImageIDs); err != nil {
				return Product{}, false, err
			}
		}
		if err = insertVariantImages(ctx, tx, id, variantImageIDs, variantImageURLs, partial); err != nil {
			return Product{}, false, err
		}
	}
	// Source title, description and bullet changes invalidate group inputs in
	// the migration trigger. Recompute only for groups captured by the locked
	// source lookup; ungrouped collection saves pay no additional SQL query.
	for _, groupID := range groupIDs {
		digest, digestErr := productGroupInputDigest(ctx, tx, owner, groupID)
		if digestErr != nil {
			return Product{}, false, digestErr
		}
		if _, err = tx.Exec(ctx, `UPDATE app.product_groups SET input_digest=$3
			WHERE id=$1::uuid AND owner_user_id=$2::uuid`, groupID, owner, digest); err != nil {
			return Product{}, false, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return Product{}, false, err
	}
	result, err := s.Get(ctx, owner, id)
	if err != nil {
		return Product{ID: id, Status: status}, created, fmt.Errorf("%w: %v", ErrReadback, err)
	}
	return result, created, nil
}

func (s *Store) Get(ctx context.Context, owner, id string) (Product, error) {
	if !ValidUserID(owner) || !ValidUserID(id) {
		return Product{}, ErrNotFound
	}
	p := Product{Images: []Image{}, Variants: []Variant{}, BulletPoints: []string{}, Warnings: []string{}}
	var rawBullets, rawWarnings []byte
	var first, last time.Time
	err := s.DB.QueryRow(ctx, `SELECT id::text,source_platform,source_site,source_url,normalized_url,title,price::text,currency,category,description,bullet_points,collection_status,collection_warnings,first_collected_at,last_collected_at,
    (SELECT o.id::text FROM app.own_products o WHERE o.source_product_id=app.source_products.id AND o.owner_user_id=app.source_products.owner_user_id)
    FROM app.source_products WHERE id=$1 AND owner_user_id=$2`, id, owner).Scan(&p.ID, &p.Platform, &p.Site, &p.SourceURL, &p.NormalizedURL, &p.Title, &p.Price, &p.Currency, &p.Category, &p.Description, &rawBullets, &p.Status, &rawWarnings, &first, &last, &p.OwnProductID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Product{}, ErrNotFound
	}
	if err != nil {
		return Product{}, err
	}
	p.FirstCollectedAt, p.LastCollectedAt = first.UTC().Format(time.RFC3339Nano), last.UTC().Format(time.RFC3339Nano)
	if err = json.Unmarshal(rawBullets, &p.BulletPoints); err != nil {
		return Product{}, err
	}
	if err = json.Unmarshal(rawWarnings, &p.Warnings); err != nil {
		return Product{}, err
	}

	// Read every variant before the images; indexing by ID eliminates one
	// network round trip per variant while preserving sort_order/id order.
	variants, err := s.DB.Query(ctx, `SELECT id::text,attributes,price::text,currency,source_child_id,source_child_id_provenance FROM app.source_product_variants WHERE source_product_id=$1 ORDER BY sort_order,id`, id)
	if err != nil {
		return Product{}, err
	}
	variantIndex := make(map[string]int)
	for variants.Next() {
		var variantID string
		var attrs []byte
		item := Variant{ImageURLs: []string{}}
		if err = variants.Scan(&variantID, &attrs, &item.Price, &item.Currency, &item.SourceChildID, &item.SourceChildIDProvenance); err != nil {
			break
		}
		if err = json.Unmarshal(attrs, &item.Attributes); err != nil {
			break
		}
		variantIndex[variantID] = len(p.Variants)
		p.Variants = append(p.Variants, item)
	}
	if err == nil {
		err = variants.Err()
	}
	variants.Close()
	if err != nil {
		return Product{}, err
	}

	// One image query covers main, additional and variant images. The global
	// order also preserves image_order/id within each separate image group.
	images, err := s.DB.Query(ctx, `SELECT variant_id::text,image_url,image_type FROM app.source_product_images WHERE source_product_id=$1 ORDER BY image_order,id`, id)
	if err != nil {
		return Product{}, err
	}
	for images.Next() {
		var variantID *string
		var im Image
		if err = images.Scan(&variantID, &im.URL, &im.Type); err != nil {
			break
		}
		if variantID == nil {
			p.Images = append(p.Images, im)
		} else if index, ok := variantIndex[*variantID]; ok {
			p.Variants[index].ImageURLs = append(p.Variants[index].ImageURLs, im.URL)
		}
	}
	if err == nil {
		err = images.Err()
	}
	images.Close()
	if err != nil {
		return Product{}, err
	}
	return p, nil
}

func (s *Store) List(ctx context.Context, owner, query string, limit, offset int) ([]Summary, error) {
	return s.ListWithInboxFilter(ctx, owner, query, limit, offset, false)
}

// Inbox-only filtering is desktop opt-in; extension collection APIs retain the
// original source list and never lose provenance on product-box approval.
func (s *Store) ListWithInboxFilter(ctx context.Context, owner, query string, limit, offset int, inboxOnly bool) ([]Summary, error) {
	return listSourceProducts(ctx, s.DB, owner, query, limit, offset, inboxOnly, "")
}

const sourceProductListPredicate = `FROM app.source_products p WHERE p.owner_user_id=$1 AND ($2='' OR p.title ILIKE '%'||$2||'%')
 AND (NOT $3::boolean OR NOT EXISTS(
   SELECT 1 FROM app.own_products own WHERE own.source_product_id=p.id AND own.owner_user_id=$1
 ))
 AND ($4='' OR p.source_platform=$4)`

func listSourceProducts(ctx context.Context, db productGroupQuerier, owner, query string, limit, offset int, inboxOnly bool, platform string) ([]Summary, error) {
	if !ValidUserID(owner) {
		return nil, errors.New("invalid configured owner")
	}
	if limit < 1 || limit > 100 || offset < 0 || offset > 100000 {
		return nil, fmt.Errorf("invalid paging")
	}
	rows, err := db.Query(ctx, `SELECT p.id::text,p.title,p.source_platform,p.source_site,p.price::text,p.currency,(SELECT i.image_url FROM app.source_product_images i WHERE i.source_product_id=p.id AND i.variant_id IS NULL ORDER BY CASE WHEN i.image_type='main' THEN 0 ELSE 1 END,i.image_order LIMIT 1),p.collection_status,p.last_collected_at,
    (SELECT o.id::text FROM app.own_products o WHERE o.source_product_id=p.id AND o.owner_user_id=p.owner_user_id),
    (SELECT m.group_id::text FROM app.product_group_members m
      WHERE m.owner_user_id=p.owner_user_id AND m.source_product_id=p.id
        AND m.lifecycle='active' LIMIT 1)
     `+sourceProductListPredicate+`
 ORDER BY p.last_collected_at DESC,p.id LIMIT $5 OFFSET $6`, owner, query, inboxOnly, platform, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Summary{}
	for rows.Next() {
		var x Summary
		var t time.Time
		if err = rows.Scan(&x.ID, &x.Title, &x.Platform, &x.Site, &x.Price, &x.Currency, &x.MainImageURL, &x.Status, &t, &x.OwnProductID, &x.GroupID); err != nil {
			return nil, err
		}
		x.LastCollectedAt = t.UTC().Format(time.RFC3339Nano)
		result = append(result, x)
	}
	return result, rows.Err()
}

func (s *Store) ListSourceProductPage(ctx context.Context, owner, query string, limit, offset int, inboxOnly bool, platform string, includeTotal bool) ([]Summary, *int64, error) {
	if !includeTotal {
		items, err := listSourceProducts(ctx, s.DB, owner, query, limit, offset, inboxOnly, platform)
		return items, nil, err
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)
	items, err := listSourceProducts(ctx, tx, owner, query, limit, offset, inboxOnly, platform)
	if err != nil {
		return nil, nil, err
	}
	var total int64
	err = tx.QueryRow(ctx, `SELECT count(*) `+sourceProductListPredicate, owner, query, inboxOnly, platform).Scan(&total)
	if err != nil {
		return nil, nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return items, &total, nil
}

// Open uses one small pool; the persistent Go backend does not use Supabase Data API.
func Open(ctx context.Context, dsn string) (*Store, error) { return OpenWithMaxConns(ctx, dsn, 3) }

// Only the normal service may opt into another approved connection budget.
// Maintenance tools and migrations retain the existing three-connection default.
func OpenWithMaxConns(ctx context.Context, dsn string, maxConns int32) (*Store, error) {
	if maxConns < 2 || maxConns > 5 {
		return nil, errors.New("database pool maximum outside 2–5: phase=config category=pool_bounds")
	}
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("DATABASE_URL is empty: phase=config category=missing")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("database configuration invalid: phase=config category=%s", dbdiagnostic.Classify(err))
	}
	if cfg.MinConns > maxConns || cfg.MinIdleConns > maxConns {
		return nil, errors.New("database minimum exceeds pool maximum: phase=config category=pool_bounds")
	}
	cfg.MaxConns = maxConns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("database pool initialization failed: phase=pool_init category=%s", dbdiagnostic.Classify(err))
	}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect database failed: phase=connect category=%s", dbdiagnostic.Classify(err))
	}
	return &Store{DB: pool}, nil
}
