package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"sort"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/media"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5"
)

var ErrMoreApprovedPictures = errors.New("more approved pictures remain")

type PictureTarget struct {
	ID        string `json:"id"`
	Store     string `json:"store_id"`
	Name      string `json:"store_name"`
	Site      string `json:"site_id"`
	Pending   bool   `json:"pending"`
	Remaining int    `json:"remaining"`
	Revision  int64  `json:"product_revision"`
}

func (s *Service) PictureTargets(ctx context.Context, owner string, p collections.OwnProduct) ([]PictureTarget, error) {
	if !s.cfg.PictureUploadsEnabled {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT g.id::text,g.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),g.site_id,g.pending_asset IS NOT NULL,
 (SELECT count(DISTINCT a.value) FROM jsonb_each_text(g.assets) a WHERE NOT (g.receipts ? a.value)),g.product_revision
 FROM app.cbt_picture_grants g JOIN app.meli_store_connections c ON c.id=g.store_id AND c.owner_user_id=g.owner_user_id
 WHERE g.owner_user_id=$1 AND g.own_product_id=$2 AND (g.product_revision=$3 OR g.pending_asset IS NOT NULL) AND g.completed_at IS NULL
 AND (g.pending_asset IS NOT NULL OR g.approved_until>clock_timestamp()) AND c.status='connected' AND c.unbound_at IS NULL AND c.seller_id=g.parent_seller_id
 AND c.operations_enabled AND c.publication_enabled AND NOT c.read_only_protection AND c.marketplaces_status='verified'
 AND EXISTS(SELECT FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'site_id'=g.site_id AND m->>'user_id'=g.site_seller_id AND m->>'logistic_type'='remote')
 ORDER BY 3,4`, owner, p.ID, p.Revision)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PictureTarget])
}

// PictureApproval is read by the offline operator command only. A copy uses
// its existing asset UUID. A collected URL requires the exact reviewed bytes.
type PictureApproval struct {
	Owner, Product, Store, Site, Parent, Child, ListingType string
	Revision                                                int64
	Until                                                   time.Time
	Originals                                               map[string]struct {
		SHA256 string
		Data   []byte
	}
}

func (s *Service) RegisterPictureApproval(ctx context.Context, a PictureApproval, assets *media.AssetService) error {
	if !s.cfg.PictureUploadsEnabled || assets == nil || !a.Until.After(time.Now()) || len(a.Originals) == 0 || (a.ListingType != "gold_pro" && a.ListingType != "gold_special") {
		return ErrPublicationNotReady
	}
	r := reviewedUploads{owner: a.Owner, product: a.Product, store: a.Store, site: a.Site, parent: a.Parent, child: a.Child, listingType: a.ListingType, revision: a.Revision, until: a.Until, bySource: map[string]string{}}
	g := pictureGrant{assets: map[string]string{}, preflight: true}
	for source := range a.Originals {
		g.assets[source] = source
	}
	if err := s.reviewPictureSet(ctx, r, &g); err != nil {
		return err
	}
	g.preflight = false
	for source, original := range a.Originals {
		if collections.ValidUserID(source) {
			if len(original.Data) != 0 || original.SHA256 != "" {
				return ErrPublicationNotReady
			}
			if _, err := assets.PublicationOriginal(ctx, a.Owner, source); err != nil {
				return err
			}
			g.assets[source] = source
		} else {
			if len(original.Data) > publication.MaxPictureBytes {
				return publication.ErrPictureTooLarge
			}
			if original.SHA256 == "" {
				return ErrPublicationNotReady
			}
			id, err := assets.UploadOriginal(ctx, a.Owner, original.SHA256, bytes.NewReader(original.Data))
			if err != nil {
				return err
			}
			g.assets[source] = id
		}
	}
	return s.reviewPictureSet(ctx, r, &g)
}

type pictureGrant struct {
	preflight        bool
	id, next         string
	assets, receipts map[string]string
}

// Reserve before POST. A lost response leaves the reservation intact for manual verification.
func (g *pictureGrant) lock(ctx context.Context, tx pgx.Tx, r reviewedUploads, groups map[string][]string, managed bool) error {
	used := map[string]bool{}
	for _, sources := range groups {
		seen := map[string]bool{}
		for _, source := range sources {
			asset := g.assets[source]
			if seen[asset] || source == "" || asset == "" || (!g.preflight && !collections.ValidUserID(asset)) || (managed && source != asset) {
				return ErrPublicationNotReady
			}
			seen[asset] = true
			used[source] = true
			if g.id != "" && g.next == "" {
				r.bySource[source] = g.receipts[asset]
			}
		}
	}
	if len(used) != len(g.assets) {
		return ErrPublicationNotReady
	}
	if g.preflight {
		return nil
	}
	assets, err := json.Marshal(g.assets)
	if err != nil {
		return err
	}
	// The caller holds the store and product locks. Changing revision or renewing an
	// approval is not evidence that a previous POST of these bytes did not happen.
	// Check both grant registration and dispatch (older grants may already exist).
	if g.id == "" || g.next != "" {
		var held bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.cbt_picture_grants p
 WHERE p.owner_user_id=$1 AND p.own_product_id=$2 AND p.store_id=$3 AND p.site_id=$4
 AND p.parent_seller_id=$5 AND p.site_seller_id=$6 AND p.pending_asset IS NOT NULL
 AND p.pending_asset::text IN (SELECT value FROM jsonb_each_text($7::jsonb)))`,
			r.owner, r.product, r.store, r.site, r.parent, r.child, string(assets)).Scan(&held)
		if err != nil {
			return err
		}
		if held {
			return ErrPublicationConflict
		}
	}
	if g.id == "" {
		// Renewal rotates the confirmation ID but keeps receipts for an unchanged set.
		tag, err := tx.Exec(ctx, `INSERT INTO app.cbt_picture_grants AS prior(owner_user_id,own_product_id,store_id,product_revision,site_id,parent_seller_id,site_seller_id,listing_type_id,approved_until,assets)
 SELECT $1::uuid,$2::uuid,$3::uuid,$4::bigint,$5::text,$6::text,$7::text,$8::text,$9::timestamptz,$10::jsonb
 WHERE $9::timestamptz>clock_timestamp()
 ON CONFLICT (owner_user_id,own_product_id,product_revision,store_id,site_id)
 DO UPDATE SET id=excluded.id,approved_until=excluded.approved_until,completed_at=NULL
 WHERE prior.approved_until<=clock_timestamp() AND prior.pending_asset IS NULL
 AND prior.parent_seller_id=excluded.parent_seller_id AND prior.site_seller_id=excluded.site_seller_id
 AND prior.listing_type_id=excluded.listing_type_id AND prior.assets=excluded.assets`, r.owner, r.product, r.store, r.revision, r.site, r.parent, r.child, r.listingType, r.until, string(assets))
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrPublicationConflict
		}
		return nil
	}
	receipts, err := json.Marshal(g.receipts)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE app.cbt_picture_grants g SET pending_asset=NULLIF($13::text,'')::uuid,
 completed_at=CASE WHEN $13='' THEN clock_timestamp() END
 WHERE id=$1 AND owner_user_id=$2 AND own_product_id=$3 AND product_revision=$4 AND store_id=$5 AND site_id=$6
 AND parent_seller_id=$7 AND site_seller_id=$8 AND listing_type_id=$9 AND approved_until=$10 AND approved_until>clock_timestamp()
 AND assets=$11::jsonb AND receipts=$12::jsonb AND pending_asset IS NULL AND completed_at IS NULL
 AND NOT EXISTS(SELECT FROM app.cbt_publication_attempts a WHERE a.owner_user_id=g.owner_user_id AND a.own_product_id=g.own_product_id
 AND a.store_id=g.store_id AND a.released_at IS NULL AND (a.site_id=g.site_id OR a.state<>'success'))
 AND NOT EXISTS(SELECT FROM app.cbt_publication_jobs j WHERE j.owner_user_id=g.owner_user_id AND j.own_product_id=g.own_product_id AND j.store_id=g.store_id AND NOT j.done)
 AND NOT EXISTS(SELECT FROM app.cbt_publication_inputs i WHERE i.owner_user_id=g.owner_user_id AND i.own_product_id=g.own_product_id AND i.store_id=g.store_id AND i.site_id=g.site_id AND i.product_revision=g.product_revision AND i.approved_until>clock_timestamp())`, g.id, r.owner, r.product, r.revision, r.store, r.site, r.parent, r.child, r.listingType, r.until, string(assets), string(receipts), g.next)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrPublicationConflict
	}
	return nil
}

func (s *Service) UploadApprovedPictures(ctx context.Context, owner, product, id string, revision int64, read func(context.Context, string, string) ([]byte, error)) error {
	if !s.cfg.PictureUploadsEnabled {
		return ErrPublicationNotReady
	}
	r := reviewedUploads{owner: owner, product: product, revision: revision, bySource: map[string]string{}}
	g := pictureGrant{id: id}
	err := s.db.QueryRow(ctx, `SELECT store_id::text,site_id,parent_seller_id,site_seller_id,listing_type_id,approved_until,assets,receipts
 FROM app.cbt_picture_grants WHERE id=$1 AND owner_user_id=$2 AND own_product_id=$3 AND product_revision=$4
 AND pending_asset IS NULL AND completed_at IS NULL AND approved_until>clock_timestamp()`, id, owner, product, revision).Scan(&r.store, &r.site, &r.parent, &r.child, &r.listingType, &r.until, &g.assets, &g.receipts)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPublicationConflict
	}
	if err != nil {
		return err
	}
	pending := remainingPictureAssets(g.assets, g.receipts)
	if len(pending) > 0 {
		asset := pending[0]
		data, err := read(ctx, owner, asset)
		if errors.Is(err, publication.ErrPictureTooLarge) || len(data) > publication.MaxPictureBytes {
			return publication.ErrPictureTooLarge
		}
		if err != nil {
			return ErrPublicationNotReady
		}
		meta, _, err := media.InspectOriginal(bytes.NewReader(data))
		if err != nil {
			return ErrPublicationNotReady
		}
		var file bytes.Buffer
		writer := multipart.NewWriter(&file)
		name := "picture.jpg"
		if meta.ContentType == "image/png" {
			name = "picture.png"
		}
		part, err := writer.CreateFormFile("file", name)
		if err != nil {
			return err
		}
		if _, err = part.Write(data); err != nil {
			return err
		}
		if err = writer.Close(); err != nil {
			return err
		}
		auth, child, err := s.RequireSiteConnection(ctx, owner, r.store, r.site, "remote")
		if err != nil || child != r.child || auth.SellerID != r.parent {
			return ErrPublicationNotReady
		}
		g.next = asset
		if err = s.reviewPictureSet(ctx, r, &g); err != nil {
			return err
		}
		pic, status, sendErr := s.uploadPicture(ctx, auth.AccessToken, writer.FormDataContentType(), file)
		if sendErr != nil && status == 0 {
			return ErrPublicationReadback
		}
		save, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		tag, err := s.db.Exec(save, `UPDATE app.cbt_picture_grants SET pending_asset=NULL,
 receipts=CASE WHEN $3::text='' THEN receipts ELSE receipts||jsonb_build_object($2::text,$3::text) END
 WHERE id=$1 AND pending_asset=$2::text::uuid AND owner_user_id=$4 AND own_product_id=$5 AND product_revision=$6`, id, asset, pic, owner, product, revision)
		stop()
		if err != nil || tag.RowsAffected() != 1 {
			return ErrPublicationReadback
		}
		if sendErr != nil {
			return sendErr
		}
		g.receipts[asset] = pic
		// One upstream POST per confirmed HTTP request. Persisted receipts,
		// not an in-memory cursor, determine the next step after a reload.
		if len(pending) > 1 {
			return ErrMoreApprovedPictures
		}
	}
	g.next = ""
	return s.reviewPictureSet(ctx, r, &g)
}

func remainingPictureAssets(assets, receipts map[string]string) []string {
	seen := make(map[string]bool)
	var remaining []string
	for _, id := range assets {
		if !seen[id] && receipts[id] == "" {
			remaining = append(remaining, id)
			seen[id] = true
		}
	}
	sort.Strings(remaining)
	return remaining
}
