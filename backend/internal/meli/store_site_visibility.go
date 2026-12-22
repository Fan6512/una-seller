package meli

import (
	"context"
	"regexp"
)

type HiddenStoreSite struct {
	StoreID string `json:"store_id"`
	SiteID  string `json:"site_id"`
}

var storeSitePreferenceID = regexp.MustCompile("^[A-Z][A-Z0-9]{2,7}$")

func ValidStoreSitePreferenceID(siteID string) bool { return storeSitePreferenceID.MatchString(siteID) }

func (s *Service) HiddenStoreSites(ctx context.Context, owner string) ([]HiddenStoreSite, error) {
	rows, err := s.db.Query(ctx, `SELECT p.store_id::text, p.site_id
FROM app.user_hidden_store_sites p
JOIN app.meli_store_connections s ON s.id = p.store_id AND s.owner_user_id = p.owner_user_id
WHERE p.owner_user_id = $1::uuid
ORDER BY p.store_id, p.site_id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]HiddenStoreSite, 0)
	for rows.Next() {
		var item HiddenStoreSite
		if err := rows.Scan(&item.StoreID, &item.SiteID); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Service) SetStoreSiteVisible(ctx context.Context, owner, storeID, siteID string, visible bool) error {
	if !validUUID(storeID) || !ValidStoreSitePreferenceID(siteID) {
		return ErrStoreNotFound
	}
	// Re-check ownership and the official site mapping within the mutation.
	// A single site is updated; another device's edits to other sites survive.
	const owned = `WITH owned AS MATERIALIZED (
SELECT s.owner_user_id, s.id
FROM app.meli_store_connections s
WHERE s.owner_user_id=$1::uuid AND s.id=$2::uuid
  AND s.marketplaces_status='verified'
  AND EXISTS (SELECT 1 FROM jsonb_array_elements(s.marketplaces) m WHERE m->>'site_id'=$3)
FOR SHARE OF s
), changed AS (`
	const hide = `INSERT INTO app.user_hidden_store_sites(owner_user_id,store_id,site_id)
SELECT owner_user_id,id,$3 FROM owned ON CONFLICT DO NOTHING RETURNING 1`
	const show = `DELETE FROM app.user_hidden_store_sites p USING owned
WHERE p.owner_user_id=owned.owner_user_id AND p.store_id=owned.id AND p.site_id=$3 RETURNING 1`
	action := hide
	if visible {
		action = show
	}
	var found bool
	if err := s.db.QueryRow(ctx, owned+action+`) SELECT EXISTS(SELECT 1 FROM owned)`, owner, storeID, siteID).Scan(&found); err != nil {
		return err
	}
	if !found {
		return ErrStoreNotFound
	}
	return nil
}
