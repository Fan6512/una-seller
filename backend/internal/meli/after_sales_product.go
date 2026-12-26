package meli

import (
	"context"
	"encoding/json"
)

// Only exact, locally synchronized order/listing evidence is projected. A pack
// or shipment with multiple orders, an order with multiple product lines, or an
// ambiguous listing mapping deliberately yields no arbitrary product.
type AfterSalesProduct struct {
	OrderID   string `json:"order_id,omitempty"`
	ItemID    string `json:"item_id,omitempty"`
	Title     string `json:"product_title,omitempty"`
	Thumbnail string `json:"product_image_url,omitempty"`
}

type afterSalesProductTarget struct {
	Index   int    `json:"idx"`
	Store   string `json:"store"`
	Site    string `json:"site"`
	Parent  string `json:"parent"`
	Seller  string `json:"seller"`
	Kind    string `json:"kind"`
	Related string `json:"related"`
}

// A bounded local batch (not a platform request and not one DB call per row).
// Enforce the current owner/store/site/seller mapping, then join only the
// explicit relation type; never treat an unknown claim resource as an order ID.
func (s *Service) afterSalesProducts(ctx context.Context, owner string, targets []afterSalesProductTarget) (map[int]AfterSalesProduct, error) {
	out := make(map[int]AfterSalesProduct)
	if len(targets) == 0 {
		return out, nil
	}
	payload, err := json.Marshal(targets)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `
WITH targets AS (
	SELECT * FROM jsonb_to_recordset($2::jsonb) AS t(idx int,store uuid,site text,parent text,seller text,kind text,related text)
), scoped AS (
	SELECT t.* FROM targets t JOIN app.meli_store_connections c ON c.id=t.store
	WHERE c.owner_user_id=$1::uuid AND c.seller_id=t.parent AND c.status='connected' AND c.marketplaces_status='verified'
	AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'site_id'=t.site AND m->>'user_id'=t.seller)
	AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'user_id'=t.seller AND m->>'site_id' IS DISTINCT FROM t.site)
)
SELECT t.idx,COALESCE(o.order_id,''),COALESCE(item.id,''),
	COALESCE(NULLIF(o.line->>'title',''),listing.title,''),
	COALESCE(o.line->>'image_url',''),COALESCE(listing.thumbnail,'')
FROM scoped t
LEFT JOIN LATERAL (
	SELECT CASE WHEN count(*)=1 AND bool_and(x.scope_ok) THEN min(x.order_id) END AS order_id,
	       CASE WHEN count(*)=1 AND bool_and(x.scope_ok) THEN min(x.logistic_type) END AS logistic,
	       CASE WHEN count(*)=1 AND bool_and(x.scope_ok) THEN min(x.line::text)::jsonb END AS line
	FROM (
		SELECT o.order_id,o.logistic_type,
			(o.site_id=t.site AND o.seller_id=t.seller AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m
			 WHERE m->>'site_id'=o.site_id AND m->>'user_id'=o.seller_id AND m->>'logistic_type'=o.logistic_type)) AS scope_ok,
			CASE WHEN jsonb_array_length(o.order_items)=1 THEN o.order_items->0 END AS line
		FROM app.meli_orders o
		JOIN app.meli_store_connections c ON c.id=o.store_id AND c.owner_user_id=$1::uuid
		WHERE o.store_id=t.store
		AND ((t.kind='order' AND o.order_id=t.related) OR
		     (t.kind='pack' AND o.pack_id=t.related) OR
		     (t.kind='shipment' AND o.shipment_id=t.related) OR
             (t.kind='payment' AND o.billing_snapshot->>'shipment_id'=COALESCE(o.shipment_id,'')
              AND o.billing_snapshot->'preview'->>'order_id'=o.order_id
              AND o.billing_snapshot->'preview'->'available'='true'::jsonb
              AND EXISTS (SELECT 1 FROM jsonb_array_elements(CASE
                 WHEN jsonb_typeof(o.billing_snapshot->'preview'->'payments')='array'
                 THEN o.billing_snapshot->'preview'->'payments' ELSE '[]'::jsonb END) payment
                 WHERE payment->>'payment_id'=t.related)))
		LIMIT 2
	) x
) o ON true
LEFT JOIN LATERAL (
	SELECT CASE WHEN t.kind='listing' THEN t.related ELSE o.line->>'item_id' END AS id
) item ON true
LEFT JOIN LATERAL (
	SELECT CASE WHEN count(*)=1 THEN min(p.details->>'title') END AS title,
	       CASE WHEN count(*)=1 THEN min(COALESCE(NULLIF(p.details->>'secure_thumbnail',''),NULLIF(p.details->'pictures'->0->>'secure_url',''))) END AS thumbnail
	FROM app.meli_published_listings p
	JOIN app.meli_store_connections c ON c.id=p.store_id AND c.owner_user_id=$1::uuid
	WHERE p.store_id=t.store AND p.site_id=t.site
	AND (p.listing_id=item.id OR (item.id LIKE 'CBT%' AND
	    (p.details->>'cbt_item_id'=item.id OR p.details->>'parent_item_id'=item.id)
	    AND COALESCE(p.details->>'cbt_item_id','') IN ('',item.id)
	    AND COALESCE(p.details->>'parent_item_id','') IN ('',item.id)))
	AND (t.kind='listing' OR p.logistic_type=o.logistic)
	AND p.details->>'seller_id'=t.seller AND p.details->>'id'=p.listing_id AND p.details->>'site_id'=t.site
	AND p.detail_unavailable_at IS NULL
	AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m
	    WHERE m->>'site_id'=p.site_id AND m->>'user_id'=t.seller AND m->>'logistic_type'=p.logistic_type)
) listing ON true
WHERE t.related<>''`, owner, payload)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var index int
		var p AfterSalesProduct
		var orderURL, listingURL string
		if err := rows.Scan(&index, &p.OrderID, &p.ItemID, &p.Title, &orderURL, &listingURL); err != nil {
			return nil, err
		}
		if !listingID.MatchString(p.ItemID) {
			p.ItemID, p.Title = "", ""
		} else {
			if orderImageURLAllowed(orderURL) {
				p.Thumbnail = orderURL
			} else if orderImageURLAllowed(listingURL) {
				p.Thumbnail = listingURL
			}
		}
		out[index] = p
	}
	return out, rows.Err()
}

func afterSalesProductRelation(kind, resourceType string) string {
	switch kind {
	case "question":
		return "listing"
	case "message":
		return "pack"
	case "claim":
		switch resourceType {
		case "order", "shipment", "pack", "payment":
			return resourceType
		}
	}
	return ""
}
