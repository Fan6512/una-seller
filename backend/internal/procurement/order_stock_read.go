package procurement

import (
	"context"
	"time"
)

// The authenticated caller supplies owner separately. This read is isolated
// until Core revocation fencing and D1 are available. Only explicit variation
// and element IDs qualify. Missing joins must never drop part of the demand.
type orderStockScope struct {
	store, site, logistic, seller, order, account, warehouse string
}

func (r *Repository) readOrderStock(ctx context.Context, owner string, s orderStockScope) (map[string]stockBalance, error) {
	tx, ctx, release, err := r.beginBounded(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	rows, err := tx.Query(ctx, `
 SELECT jsonb_array_length(o.order_items), line->>'element_id', (line->>'quantity')::bigint,
 m.goods_id,m.goods_sku_id,w.warehouse_id,a.auth_revision,w.revision,
 c.sync_epoch,c.status,c.available,c.observed_at,statement_timestamp(),
 (a.lease_token IS NULL AND c.auth_revision=a.auth_revision AND c.warehouse_revision=w.revision)
 FROM app.meli_orders o
 JOIN app.meli_store_connections t ON t.id=o.store_id AND t.owner_user_id=$1::uuid
 AND t.refresh_lock IS NULL AND t.operations_enabled AND t.status='connected' AND t.marketplaces_status='verified'
 AND t.access_token_expires_at>clock_timestamp()
 JOIN app.procurement_accounts a ON a.owner_user_id=t.owner_user_id AND a.id=$7::uuid AND a.status='active'
 JOIN app.procurement_warehouses w ON w.account_id=a.id AND w.warehouse_id=$8 AND w.status='active' AND w.auth_revision=a.auth_revision
 CROSS JOIN LATERAL jsonb_array_elements(o.order_items) AS items(line)
 JOIN app.warehouse_sku_mapping m ON m.account_id=a.id AND m.auth_revision=a.auth_revision AND m.status='confirmed'
 AND m.store_id=t.id AND m.store_generation=t.procurement_generation AND m.parent_seller_id=t.seller_id AND m.site_id=o.site_id
 AND m.logistic_type=o.logistic_type AND m.child_seller_id=o.seller_id
 AND m.item_id=line->>'item_id' AND m.variant_key='variation:'||(line->>'variation_id')
 JOIN app.warehouse_stock_cache c ON c.account_id=a.id AND c.warehouse_id=w.warehouse_id
 AND c.goods_id=m.goods_id AND c.goods_sku_id=m.goods_sku_id
 WHERE o.store_id=$2::uuid AND o.site_id=$3 AND o.logistic_type=$4 AND o.seller_id=$5 AND o.order_id=$6
 AND jsonb_array_length(o.order_items) BETWEEN 1 AND 500
 AND jsonb_typeof(line->'element_id')='string' AND jsonb_typeof(line->'variation_id')='string'
 AND jsonb_typeof(line->'quantity')='number' AND line->>'quantity' ~ '^[1-9][0-9]{0,17}$'
 AND COALESCE(line->'variation_attributes_conflict','false'::jsonb)='false'::jsonb
 AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(t.marketplaces) x WHERE x->>'user_id'=o.seller_id AND x->>'site_id' IS DISTINCT FROM o.site_id)
AND (SELECT count(*)=1 AND min(x->>'user_id')=o.seller_id FROM jsonb_array_elements(t.marketplaces) x
 WHERE x->>'site_id'=o.site_id AND x->>'logistic_type'=o.logistic_type)
 LIMIT 501`, owner, s.store, s.site, s.logistic, s.seller, s.order, s.account, s.warehouse)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lines []stockDemand
	var count int
	var now time.Time
	for rows.Next() {
		var d stockDemand
		c := &d.observation
		if err := rows.Scan(&count, &d.line, &d.quantity, &d.goods, &d.sku, &c.WarehouseID, &c.AuthRevision, &c.WarehouseRevision, &c.SyncEpoch, &c.Status, &c.Available, &c.ObservedAt, &now, &c.UsableNow); err != nil {
			return nil, err
		}
		c.GoodsID, c.GoodsSKUID = d.goods, d.sku
		lines = append(lines, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(lines) == 0 || len(lines) != count {
		return nil, ErrNotFound
	}
	return previewWarehouse(s.warehouse, lines[0].observation.AuthRevision, now, lines)
}
