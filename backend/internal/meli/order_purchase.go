package meli

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

var (
	ErrTrackingUnavailable   = errors.New("tracking purchase needs single line and schema")
	ErrOrderPurchaseInvalid  = errors.New("invalid order purchase details")
	ErrOrderPurchaseConflict = errors.New("order purchase version changed")
)

var purchaseIDPattern = regexp.MustCompile("^[0-9]{8,40}$")
var purchaseTrackingPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_/-]{2,79}$`)
var purchaseCostPattern = regexp.MustCompile("^(0|[1-9][0-9]{0,11})(\\.[0-9]{1,2})?$")

// OrderPurchase is a local procurement note. It never changes a Mercado Libre order.
type OrderPurchase struct {
	OrderID                string    `json:"order_id"`
	PurchaseOrderID        string    `json:"purchase_order_id"`
	CostCNY                *string   `json:"cost_cny"`
	Source                 string    `json:"source"`
	WarehouseAddress       string    `json:"warehouse_address"`
	PurchaseTrackingNumber string    `json:"purchase_tracking_number"`
	UpdatedAt              time.Time `json:"updated_at"`
}

// ManualSourcing carries whole-order notes, independent of official logistics.
// Freight is a component of the existing purchase total, never another deduction.
type ManualSourcing struct {
	Supplier   string     `json:"supplier"`
	OfferURL   string     `json:"offer_url"`
	FreightCNY string     `json:"freight_cny"`
	Dispatched bool       `json:"dispatched"`
	UpdatedAt  *time.Time `json:"updated_at"`
}

var offerPattern = regexp.MustCompile("^https://detail[.]1688[.]com/offer/[1-9][0-9]{0,29}[.]html$")

func (v ManualSourcing) valid(cost, tracking string) bool {
	if !utf8.ValidString(v.Supplier) || utf8.RuneCountInString(v.Supplier) > 120 ||
		strings.TrimSpace(v.Supplier) != v.Supplier || strings.IndexFunc(v.Supplier, unicode.IsControl) >= 0 ||
		(v.OfferURL != "" && !offerPattern.MatchString(v.OfferURL)) || (v.Dispatched && tracking == "") {
		return false
	}
	if v.FreightCNY == "" {
		return true
	}
	if !purchaseCostPattern.MatchString(v.FreightCNY) || !purchaseCostPattern.MatchString(cost) {
		return false
	}
	freight, _ := ratOf(v.FreightCNY)
	total, _ := ratOf(cost)
	return freight.Cmp(total) <= 0
}

const purchaseSelect = `WITH connection AS (` + orderConnection + `)
 SELECT o.order_id, p.purchase_order_id,
 CASE WHEN p.cost_cny IS NULL THEN NULL ELSE trim_scale(p.cost_cny)::text END,
 p.cost_source,p.updated_at,
 COALESCE(p.warehouse_address,''),COALESCE(p.purchase_tracking_number,''),
 COALESCE(m.supplier,''),COALESCE(m.offer_url,''),COALESCE(trim_scale(m.freight_cny)::text,''),COALESCE(m.dispatched,false),m.updated_at
 FROM app.meli_orders o
 JOIN connection c ON c.id=o.store_id AND c.child_id=o.seller_id
 LEFT JOIN app.order_manual_sourcing m ON
 (m.store_id,m.site_id,m.logistic_type,m.seller_id,m.order_id)=
 (o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)
 LEFT JOIN app.meli_order_purchases p ON
 (p.store_id,p.site_id,p.logistic_type,p.seller_id,p.order_id)=
 (o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)
 WHERE c.status<>'disconnected' AND o.site_id=$3 AND o.logistic_type=$4 AND o.order_id=$5`

// GetOrderPurchase returns nil when an existing cached order has no procurement link.
// It uses the *current* verified child-seller mapping in the same read statement.
func (s *Service) GetOrderPurchase(ctx context.Context, owner, store string, scope OrderScope, id string) (*OrderPurchase, error) {
	return s.GetOrderPurchaseDetails(ctx, owner, store, scope, id, new(ManualSourcing))
}

func (s *Service) GetOrderPurchaseDetails(ctx context.Context, owner, store string, scope OrderScope, id string, notes *ManualSourcing) (*OrderPurchase, error) {
	if !validUUID(store) || !orderScopeValid(scope) || !orderNumber(id) {
		return nil, ErrOrderNotFound
	}
	var orderID string
	var purchaseID, amount, source sql.NullString
	var updated sql.NullTime
	var warehouse, tracking string
	err := s.db.QueryRow(ctx, purchaseSelect, store, owner, scope.Site, scope.Logistic, id).
		Scan(&orderID, &purchaseID, &amount, &source, &updated, &warehouse, &tracking, &notes.Supplier, &notes.OfferURL, &notes.FreightCNY, &notes.Dispatched, &notes.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	if !purchaseID.Valid {
		return nil, nil
	}
	record := &OrderPurchase{OrderID: orderID, PurchaseOrderID: purchaseID.String, Source: source.String, UpdatedAt: updated.Time, WarehouseAddress: warehouse, PurchaseTrackingNumber: tracking}
	if amount.Valid {
		record.CostCNY = &amount.String
	}
	return record, nil
}

// SaveOrderPurchase accepts manually verified 1688 order details only.
// The service never receives a client-supplied seller/owner ID.
func (s *Service) SaveOrderPurchase(ctx context.Context, owner, store string, scope OrderScope,
	id, purchaseID, costCNY string, expected *time.Time) (*OrderPurchase, error) {
	return s.SaveOrderPurchaseWithShipping(ctx, owner, store, scope, id, purchaseID, costCNY, "", "", expected)
}

// SaveOrderPurchaseWithShipping saves manual forwarding notes, without shipping anything.
func (s *Service) SaveOrderPurchaseWithShipping(ctx context.Context, owner, store string, scope OrderScope,
	id, purchaseID, costCNY, warehouse, tracking string, expected *time.Time) (*OrderPurchase, error) {
	return s.SaveManualProcurement(ctx, owner, store, scope, id, purchaseID, costCNY, warehouse, tracking, expected, nil)
}

func (s *Service) SaveManualProcurement(ctx context.Context, owner, store string, scope OrderScope,
	id, purchaseID, costCNY, warehouse, tracking string, expected *time.Time, notes *ManualSourcing) (*OrderPurchase, error) {
	if !validUUID(store) || !orderScopeValid(scope) || !orderNumber(id) {
		return nil, ErrOrderNotFound
	}
	pending := purchaseID == "" && tracking == "" && costCNY == "" && warehouse == "" && expected == nil && notes != nil && (notes.Supplier != "" || notes.OfferURL != "")
	if (notes != nil && !notes.valid(costCNY, tracking)) || (!pending && purchaseID == "" && (tracking == "" || costCNY == "")) || (purchaseID != "" && !purchaseIDPattern.MatchString(purchaseID)) || (costCNY != "" && !purchaseCostPattern.MatchString(costCNY)) ||
		!utf8.ValidString(warehouse) || utf8.RuneCountInString(warehouse) > 300 ||
		(warehouse != "" && (strings.TrimSpace(warehouse) != warehouse || strings.ContainsAny(warehouse, "\r\n\x00"))) ||
		(tracking != "" && !purchaseTrackingPattern.MatchString(tracking)) {
		return nil, ErrOrderPurchaseInvalid
	}
	input := notes
	var saved ManualSourcing
	if notes != nil {
		saved = *notes
		notes = &saved
	}
	var record OrderPurchase
	var amount sql.NullString
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// Lock the mapping and order before reading the purchase. The order also
		// serializes concurrent first writes, when there is no purchase row yet.
		var seller string
		var single bool
		err := tx.QueryRow(ctx, `WITH connection AS (`+orderConnection+` FOR SHARE OF c)
 SELECT o.seller_id,jsonb_array_length(o.order_items)=1 FROM app.meli_orders o
 JOIN connection c ON c.id=o.store_id AND c.child_id=o.seller_id
 WHERE c.status<>'disconnected' AND o.site_id=$3 AND o.logistic_type=$4 AND o.order_id=$5
 FOR NO KEY UPDATE OF o`, store, owner, scope.Site, scope.Logistic, id).Scan(&seller, &single)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrderNotFound
		}
		if err != nil {
			return err
		}
		if err := checkLockedStoreAction(ctx, tx, owner, store, storeManualBusinessChange, false); err != nil {
			return err
		}
		if notes != nil {
			// The order lock serializes sourcing and linking, including first writes.
			var current ManualSourcing
			var linked, versionMatches bool
			err = tx.QueryRow(ctx, `SELECT COALESCE(m.supplier,''),COALESCE(m.offer_url,''),COALESCE(trim_scale(m.freight_cny)::text,''),
			COALESCE(m.dispatched,false),m.updated_at,p.order_id IS NOT NULL, p.updated_at IS NOT DISTINCT FROM $6::timestamptz
			FROM (SELECT $1::uuid store_id,$2::text site_id,$3::text logistic_type,$4::text seller_id,$5::text order_id) k
			LEFT JOIN app.order_manual_sourcing m USING(store_id,site_id,logistic_type,seller_id,order_id)
			LEFT JOIN app.meli_order_purchases p USING(store_id,site_id,logistic_type,seller_id,order_id)`, store, scope.Site, scope.Logistic, seller, id, expected).Scan(&current.Supplier, &current.OfferURL, &current.FreightCNY, &current.Dispatched, &current.UpdatedAt, &linked, &versionMatches)
			if err != nil {
				return err
			}
			if pending && linked {
				return ErrOrderPurchaseConflict
			}
			if strings.Contains(notes.FreightCNY, ".") {
				notes.FreightCNY = strings.TrimSuffix(strings.TrimRight(notes.FreightCNY, "0"), ".")
			}
			if current.Supplier != notes.Supplier || current.OfferURL != notes.OfferURL || current.FreightCNY != notes.FreightCNY || current.Dispatched != notes.Dispatched {
				if !versionMatches || (notes.UpdatedAt == nil) != (current.UpdatedAt == nil) || (notes.UpdatedAt != nil && !notes.UpdatedAt.Equal(*current.UpdatedAt)) {
					return ErrOrderPurchaseConflict
				}
				err = tx.QueryRow(ctx, `INSERT INTO app.order_manual_sourcing AS m
				(store_id,site_id,logistic_type,seller_id,order_id,supplier,offer_url,freight_cny,dispatched)
				VALUES ($1,$2,$3,$4,$5,$6,$7,NULLIF($8,'')::numeric,$9)
				ON CONFLICT(store_id,site_id,logistic_type,seller_id,order_id) DO UPDATE SET
				supplier=excluded.supplier,offer_url=excluded.offer_url,freight_cny=excluded.freight_cny,dispatched=excluded.dispatched,
				updated_at=GREATEST(clock_timestamp(),m.updated_at+interval '1 microsecond') RETURNING updated_at`, store, scope.Site, scope.Logistic, seller, id, notes.Supplier, notes.OfferURL, notes.FreightCNY, notes.Dispatched).Scan(&notes.UpdatedAt)
				if err != nil {
					return err
				}
			} else {
				notes.UpdatedAt = current.UpdatedAt
			}
			if pending {
				return nil
			}
		}
		if purchaseID == "" {
			var enabled bool
			if err := tx.QueryRow(ctx, trackingSchema).Scan(&enabled); err != nil {
				return err
			}
			if !single || !enabled {
				return ErrTrackingUnavailable
			}
		}
		err = tx.QueryRow(ctx, `WITH supplied AS (
 SELECT $6::text AS purchase_order_id,NULLIF($7,'')::numeric AS cost_cny,
 $9::text AS warehouse_address,$10::text AS purchase_tracking_number
 ), existing AS (
 SELECT p.*,p.purchase_order_id=s.purchase_order_id AND p.cost_cny IS NOT DISTINCT FROM s.cost_cny
   AND p.warehouse_address=s.warehouse_address AND p.purchase_tracking_number=s.purchase_tracking_number
   AND p.cost_source='manual' AS same
 FROM app.meli_order_purchases p CROSS JOIN supplied s
 WHERE (p.store_id,p.site_id,p.logistic_type,p.seller_id,p.order_id)=($1::uuid,$2,$3,$4,$5)
 ), written AS (
 INSERT INTO app.meli_order_purchases AS p
 (store_id,site_id,logistic_type,seller_id,order_id,purchase_order_id,cost_cny,cost_source,warehouse_address,purchase_tracking_number)
 SELECT $1::uuid,$2,$3,$4,$5,s.purchase_order_id,s.cost_cny,'manual',
 s.warehouse_address,s.purchase_tracking_number FROM supplied s
 WHERE ($8::timestamptz IS NULL AND NOT EXISTS(SELECT 1 FROM existing))
    OR EXISTS(SELECT 1 FROM existing WHERE NOT same AND updated_at=$8
 AND (purchase_order_id='')=(s.purchase_order_id='')
 AND ($11 OR NOT EXISTS (SELECT 1 FROM app.order_manual_sourcing m
 WHERE (m.store_id,m.site_id,m.logistic_type,m.seller_id,m.order_id)=($1::uuid,$2,$3,$4,$5)
 AND (m.dispatched OR m.freight_cny IS NOT NULL))))
 ON CONFLICT (store_id,site_id,logistic_type,seller_id,order_id) DO UPDATE
 SET purchase_order_id=EXCLUDED.purchase_order_id,cost_cny=EXCLUDED.cost_cny,
 warehouse_address=EXCLUDED.warehouse_address,purchase_tracking_number=EXCLUDED.purchase_tracking_number,
 cost_source='manual',updated_at=GREATEST(clock_timestamp(),p.updated_at+interval '1 microsecond')
 RETURNING order_id,purchase_order_id,cost_cny,cost_source,updated_at,warehouse_address,purchase_tracking_number
 )
 SELECT order_id,purchase_order_id,trim_scale(cost_cny)::text,cost_source,updated_at,warehouse_address,purchase_tracking_number FROM written
 UNION ALL
 SELECT order_id,purchase_order_id,trim_scale(cost_cny)::text,cost_source,updated_at,warehouse_address,purchase_tracking_number FROM existing WHERE same`,
			store, scope.Site, scope.Logistic, seller, id, purchaseID, costCNY, expected, warehouse, tracking, notes != nil).
			Scan(&record.OrderID, &record.PurchaseOrderID, &amount, &record.Source,
				&record.UpdatedAt, &record.WarehouseAddress, &record.PurchaseTrackingNumber)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrderPurchaseConflict
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if input != nil {
		*input = saved
	}
	if pending {
		return nil, nil
	}
	if amount.Valid {
		record.CostCNY = &amount.String
	}
	return &record, nil
}

// ListPurchaseWarehouses returns recent manually entered addresses within the
// verified seller scope. It is not a freight forwarder directory or API.
func (s *Service) ListPurchaseWarehouses(ctx context.Context, owner, store string, scope OrderScope) ([]string, error) {
	if !orderScopeValid(scope) {
		return nil, ErrStoreNotFound
	}
	if err := s.authorizeOrderRead(ctx, owner, store, scope); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `WITH connection AS (`+orderConnection+`)
 SELECT DISTINCT p.warehouse_address FROM app.meli_order_purchases p
 JOIN connection c ON c.id=p.store_id AND c.child_id=p.seller_id
 WHERE c.status<>'disconnected' AND p.site_id=$3 AND p.logistic_type=$4
 AND p.warehouse_address<>'' ORDER BY p.warehouse_address LIMIT 20`,
		store, owner, scope.Site, scope.Logistic)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []string{}
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return nil, err
		}
		values = append(values, address)
	}
	return values, rows.Err()
}

// 0059 guarantees empty IDs have a manual tracking number and a non-null CNY amount.
const trackingSchema = `SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='app.meli_order_purchases'::regclass AND conname='purchase_manual_tracking_v2' AND convalidated AND contype='c')`

func (s *Service) TrackingPurchaseEnabled(ctx context.Context, owner, store string, scope OrderScope, id string) bool {
	var enabled bool
	return s.db.QueryRow(ctx, `WITH connection AS (`+orderConnection+`)
 SELECT jsonb_array_length(o.order_items)=1 AND (`+trackingSchema+`)
 FROM app.meli_orders o JOIN connection c ON c.id=o.store_id AND c.child_id=o.seller_id
 WHERE c.status<>'disconnected' AND o.site_id=$3 AND o.logistic_type=$4 AND o.order_id=$5`, store, owner, scope.Site, scope.Logistic, id).Scan(&enabled) == nil && enabled
}
