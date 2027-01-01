package meli

import (
	"context"
	"errors"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/procurement"
	"github.com/jackc/pgx/v5"
)

func (s *Service) HXYEnabled() bool { return s.cfg.HXYTracking.Receipts != nil }
func (s *Service) ReadHXY(ctx context.Context, owner, store string, scope OrderScope, id, expectedRevision string) (procurement.TrackingReport, error) {
	return s.cfg.HXYTracking.Read(ctx, func(ctx context.Context) (procurement.SalesLink, error) {
		return s.salesLink(ctx, owner, store, scope, id, expectedRevision)
	})
}

func (s *Service) BuyerReadEnabled() bool { return s.cfg.BuyerReader != nil }

// Recheck current Core scope, mapping uniqueness, order and manual revisions
// in one statement on either side of the external read. No lock spans I/O.
func (s *Service) salesLink(ctx context.Context, owner, store string, scope OrderScope, id, expectedRevision string) (procurement.SalesLink, error) {
	var link procurement.SalesLink
	if !validUUID(store) || !orderScopeValid(scope) || !orderNumber(id) {
		return link, ErrOrderNotFound
	}
	link.Owner, link.Store, link.Site, link.Logistic, link.Order = owner, store, scope.Site, scope.Logistic, id
	var revision time.Time
	err := s.db.QueryRow(ctx, `WITH connection AS (`+orderConnection+`)
 SELECT c.seller_id,o.seller_id,c.procurement_generation::text,o.updated_at,p.updated_at,
 COALESCE(p.purchase_order_id,''),COALESCE(trim_scale(p.cost_cny)::text,''),COALESCE(p.purchase_tracking_number,''),
 EXISTS (SELECT 1 FROM app.meli_order_purchases other JOIN app.meli_store_connections oc ON oc.id=other.store_id
 WHERE oc.owner_user_id=c.owner_user_id AND other.purchase_order_id=p.purchase_order_id
 AND (other.store_id,other.site_id,other.logistic_type,other.seller_id,other.order_id)<>
 (o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id))
 FROM connection x JOIN app.meli_store_connections c ON c.id=x.id
 JOIN app.meli_orders o ON o.store_id=x.id AND o.seller_id=x.child_id
 JOIN app.meli_order_purchases p USING (store_id,site_id,logistic_type,order_id)
 WHERE c.status='connected' AND app.procurement_marketplaces_valid(c.marketplaces,c.seller_id) AND c.access_token_expires_at>clock_timestamp() AND c.refresh_lock IS NULL AND c.refresh_lease_until IS NULL AND c.operations_enabled AND c.unbound_at IS NULL AND p.seller_id=o.seller_id
 AND (SELECT count(*) FROM connection)=1 AND o.site_id=$3 AND o.logistic_type=$4 AND o.order_id=$5`, store, owner, scope.Site, scope.Logistic, id).Scan(
		&link.Parent, &link.Child, &link.Generation, &link.UpdatedAt, &revision, &link.Purchase, &link.Cost, &link.Tracking, &link.Shared)
	if errors.Is(err, pgx.ErrNoRows) {
		return link, ErrOrderNotFound
	}
	if err != nil {
		return link, err
	}

	link.UpdatedAt = link.UpdatedAt.UTC()
	link.ManualRevision = revision.Format(time.RFC3339Nano)
	if link.ManualRevision != expectedRevision {
		return procurement.SalesLink{}, ErrOrderPurchaseConflict
	}
	return link, nil
}

func (s *Service) ReadBuyerOrder(ctx context.Context, owner, store string, scope OrderScope, id, expectedRevision string) (procurement.BuyerReport, error) {
	if !s.BuyerReadEnabled() {
		return procurement.BuyerReport{}, ErrTrackingUnavailable
	}
	return procurement.ReadBuyer(ctx, s.cfg.BuyerReader, func(ctx context.Context) (procurement.SalesLink, error) {
		return s.salesLink(ctx, owner, store, scope, id, expectedRevision)
	})
}
