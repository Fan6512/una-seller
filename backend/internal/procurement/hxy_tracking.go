package procurement

import (
	"context"
	"errors"
	"time"
)

// Warehouse facts must come from an independent, authorized parcel source.
// An order tab, elapsed time or missing result cannot establish non-receipt.
type ParcelScope struct {
	Link              SalesLink
	Binding, Approval string
}
type WarehouseEvent struct {
	Scope      ParcelScope
	ObservedAt time.Time
	State      string
}
type HXYTracking struct {
	Receipts  *Repository
	Warehouse func(context.Context, ParcelScope) (WarehouseEvent, error)
}
type TrackingReport struct {
	Revision      string     `json:"revision"`
	Domestic      string     `json:"domestic"`
	Purchase      string     `json:"purchase"`
	Warehouse     string     `json:"warehouse"`
	Processing    string     `json:"processing"`
	International string     `json:"international,omitempty"`
	ObservedAt    *time.Time `json:"observed_at,omitempty"`
}

func (h HXYTracking) Read(ctx context.Context, snapshot func(context.Context) (SalesLink, error)) (TrackingReport, error) {
	var zero TrackingReport
	link, err := snapshot(ctx)
	if err != nil {
		return zero, err
	}
	if h.Receipts == nil || link.Site != "MLB" || link.Logistic != "remote" || !hxyDomesticTracking.MatchString(link.Tracking) {
		return zero, ErrInvalid
	}
	revision, err := time.Parse(time.RFC3339Nano, link.ManualRevision)
	if err != nil {
		return zero, ErrInvalid
	}
	// Refuse concurrent, unexpired approvals.
	resolve := func() (ParcelScope, string, error) {
		var scope ParcelScope
		scope.Link = link
		var tracking string
		err := h.Receipts.db.QueryRow(ctx, `WITH candidates AS (
 SELECT b.id::text binding,q.id::text approval,
 CASE WHEN o.shipment_snapshot->>'shipment_id'=o.shipment_id THEN COALESCE(o.shipment_snapshot->>'tracking_number','') ELSE '' END tracking
 FROM app.procurement_hxy_shop_bindings b JOIN app.procurement_hxy_order_read_approvals q ON (q.binding_id,q.owner_user_id)=(b.id,b.owner_user_id)
 JOIN app.meli_orders o ON (o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)=(b.store_id,b.site_id,b.logistic_type,b.child_seller_id,q.order_id)
 WHERE b.owner_user_id=$1 AND b.store_id=$2 AND b.parent_seller_id=$3 AND b.child_seller_id=$4 AND b.site_id=$5 AND b.logistic_type=$6
 AND q.order_id=$7 AND b.store_generation=$8 AND b.active AND q.valid_through>clock_timestamp()
 AND q.order_updated_at=$9 AND q.purchase_updated_at=$10 AND q.state<>'stopped')
 SELECT binding,approval,tracking FROM candidates WHERE (SELECT count(*) FROM candidates)=1`,
			link.Owner, link.Store, link.Parent, link.Child, link.Site, link.Logistic, link.Order, link.Generation, link.UpdatedAt, revision).Scan(&scope.Binding, &scope.Approval, &tracking)
		return scope, tracking, err
	}
	scope, international, err := resolve()
	if err != nil {
		return zero, ErrConflict
	}
	p, err := h.Receipts.readStoredHXYOrderReceipt(ctx, link.Owner, scope.Approval)
	out := TrackingReport{Revision: link.ManualRevision, Domestic: "not_observed", Purchase: "unknown", Processing: "unknown", Warehouse: "unknown", International: international}
	missing := errors.Is(err, errHXYOrderNotObserved)
	if err != nil && !missing {
		return zero, err
	}
	if !missing {
		out.Domestic, out.Purchase = p.domesticTracking, p.purchase1688Reference
	}
	if p.domesticTracking == "match" && (p.purchase1688Reference == "match" || p.purchase1688Reference == "not_reported") {
		out.Processing = p.warehouseMeaning
		if h.Warehouse != nil {
			event, e := h.Warehouse(ctx, scope)
			if e == nil && event.Scope == scope && !event.ObservedAt.IsZero() && !event.ObservedAt.After(time.Now()) {
				switch event.State {
				case "not_received", "received", "forwarded", "exception":
					out.Warehouse = event.State
					out.ObservedAt = &event.ObservedAt
				}
			}
		}
	}
	latest, err := snapshot(ctx)
	if err != nil || latest != link {
		return zero, ErrConflict
	}
	again, number, err := resolve()
	if err != nil || again != scope || number != international {
		return zero, ErrConflict
	}
	checked, err := h.Receipts.readStoredHXYOrderReceipt(ctx, link.Owner, scope.Approval)
	if missing && errors.Is(err, errHXYOrderNotObserved) {
		return out, nil
	}
	if err != nil || checked != p {
		return zero, ErrConflict
	}
	return out, nil
}
