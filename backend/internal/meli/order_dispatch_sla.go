package meli

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrOrderSLANoShipment = errors.New("order has no shipment")
var ErrOrderSLAInvalid = errors.New("invalid dispatch SLA response")
var ErrOrderSLANotApplicable = errors.New("dispatch SLA not applicable")
var orderSLAShipmentID = regexp.MustCompile(`^[1-9][0-9]{0,29}$`)
var orderSLAStatus = regexp.MustCompile(`^[a-z_]{1,40}$`)

// RefreshOrderDispatchSLA fetches the actual official CBT shipping cutoff.
// This is an explicit operation, separate from bulk order sync and the buyer
// delivery estimate. It never marks a shipment dispatched.
func (s *Service) RefreshOrderDispatchSLA(ctx context.Context, owner, store string, scope OrderScope, orderID string) (OrderRecord, error) {
	ctx = withStoreOperationScope(ctx, owner, store, false)
	if !validUUID(store) || !orderScopeValid(scope) || !orderNumber(orderID) {
		return OrderRecord{}, ErrOrderNotFound
	}
	order, err := s.getOrder(ctx, owner, store, scope, orderID, false)
	if err != nil {
		return OrderRecord{}, err
	}
	if order.Status == "cancelled" || order.Status == "cancellation_requested" || order.Status == "refunded" ||
		strings.EqualFold(scope.Logistic, "fulfillment") || strings.EqualFold(scope.Logistic, "fulfilment") {
		return OrderRecord{}, ErrOrderSLANotApplicable
	}
	if !orderSLAShipmentID.MatchString(order.ShipmentID) {
		return OrderRecord{}, ErrOrderSLANoShipment
	}
	auth, childID, err := s.RequireSiteConnection(ctx, owner, store, scope.Site, scope.Logistic)
	if err != nil {
		return OrderRecord{}, err
	}
	result, err := s.fetchDispatchSLA(ctx, auth.AccessToken, order.ShipmentID)
	if err != nil {
		return OrderRecord{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return OrderRecord{}, err
	}
	defer tx.Rollback(ctx)
	var currentShipment string
	err = tx.QueryRow(ctx, `SELECT o.shipment_id
 FROM app.meli_orders o
 JOIN app.meli_store_connections c ON c.id=o.store_id
   AND c.owner_user_id=$2::uuid AND c.status='connected'
   AND c.marketplaces_status='verified'
 WHERE o.store_id=$1::uuid AND o.site_id=$3 AND o.logistic_type=$4
   AND o.seller_id=$5 AND o.order_id=$6
   AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) AS m(value)
     WHERE m.value->>'site_id'=$3 AND m.value->>'logistic_type'=$4
       AND m.value->>'user_id'=$5)
 FOR SHARE OF c FOR NO KEY UPDATE OF o`,
		store, owner, scope.Site, scope.Logistic, childID, orderID).Scan(&currentShipment)
	if errors.Is(err, pgx.ErrNoRows) {
		return OrderRecord{}, ErrOrderAuthorizationChanged
	}
	if err != nil {
		return OrderRecord{}, err
	}
	if currentShipment != order.ShipmentID {
		return OrderRecord{}, ErrOrderAuthorizationChanged
	}
	_, err = tx.Exec(ctx, `INSERT INTO app.meli_order_dispatch_sla
 (store_id,site_id,logistic_type,seller_id,order_id,shipment_id,sla_status,expected_date,checked_at)
 VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9)
 ON CONFLICT (store_id,site_id,logistic_type,seller_id,order_id)
 DO UPDATE SET shipment_id=EXCLUDED.shipment_id,sla_status=EXCLUDED.sla_status,
 expected_date=EXCLUDED.expected_date,checked_at=EXCLUDED.checked_at
 WHERE meli_order_dispatch_sla.checked_at<=EXCLUDED.checked_at`,
		store, scope.Site, scope.Logistic, childID, orderID,
		order.ShipmentID, result.status, result.cutoff, result.checkedAt)
	if err != nil {
		return OrderRecord{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return OrderRecord{}, err
	}
	return s.getOrder(ctx, owner, store, scope, orderID, false)
}

type dispatchSLA struct {
	status    string
	cutoff    *time.Time
	checkedAt time.Time
}

func (s *Service) fetchDispatchSLA(ctx context.Context, token, shipmentID string) (dispatchSLA, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	checkedAt := time.Now().UTC()
	var raw json.RawMessage
	statusCode, err := s.orderGET(fetchCtx, token,
		"/marketplace/shipments/"+shipmentID+"/sla", &raw)
	if statusCode == http.StatusNotFound {
		return dispatchSLA{}, ErrOrderSLANoShipment
	}
	if err != nil {
		return dispatchSLA{}, err
	}
	var payload struct {
		Status       string `json:"status"`
		ExpectedDate string `json:"expected_date"`
	}
	if json.Unmarshal(raw, &payload) != nil || !orderSLAStatus.MatchString(payload.Status) ||
		(payload.Status != "on_time" && payload.Status != "delayed" &&
			payload.Status != "early" && payload.Status != "insuficient_info") {
		return dispatchSLA{}, ErrOrderSLAInvalid
	}
	var cutoff *time.Time
	if payload.ExpectedDate != "" {
		when, parseErr := time.Parse(time.RFC3339Nano, payload.ExpectedDate)
		if parseErr != nil {
			return dispatchSLA{}, ErrOrderSLAInvalid
		}
		utc := when.UTC()
		cutoff = &utc
	}
	return dispatchSLA{status: payload.Status, cutoff: cutoff, checkedAt: checkedAt}, nil
}

// Only cached, verified pending shipments are eligible. The existing shipment
// worker establishes that evidence; unknown/terminal shipments never guess.
const autoDispatchSLAPending = `o.status='paid' AND o.logistic_type='remote'
 AND o.shipment_snapshot->>'shipment_id'=o.shipment_id
 AND o.shipment_snapshot->>'status' IN ('pending','handling','ready_to_ship')
 AND COALESCE(o.shipment_snapshot->>'shipped_at','')=''`

func (s *Service) prepareAutomaticDispatchSLA(ctx context.Context, token, store string, order notifiedOrder) *dispatchSLA {
	if order.record.Status != "paid" || order.scope.Logistic != "remote" || !orderSLAShipmentID.MatchString(order.record.ShipmentID) {
		return nil
	}
	var due bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app.meli_orders o
 LEFT JOIN app.meli_order_dispatch_sla sla USING(store_id,site_id,logistic_type,seller_id,order_id)
 WHERE o.store_id=$1::uuid AND o.site_id=$2 AND o.logistic_type=$3
 AND o.seller_id=$4 AND o.order_id=$5 AND o.shipment_id=$6
 AND o.last_updated<=$7 AND `+autoDispatchSLAPending+`
 AND (sla.shipment_id IS DISTINCT FROM o.shipment_id OR sla.checked_at<now()-
 CASE WHEN sla.sla_status='unavailable' THEN interval '24 hours' ELSE interval '30 minutes' END))`,
		store, order.scope.Site, order.scope.Logistic, order.seller, order.record.ID,
		order.record.ShipmentID, order.record.LastUpdated).Scan(&due)
	if err != nil || !due {
		return nil
	}
	// A failed optional SLA read must not discard a successful order read.
	// orderGET still applies the shared upstream cooldown, including 429.
	fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	checkedAt := time.Now().UTC()
	result, err := s.fetchDispatchSLA(fetchCtx, token, order.record.ShipmentID)
	if errors.Is(err, ErrOrderSLANoShipment) || errors.Is(err, ErrOrderSLAInvalid) {
		// Local observation, never a fabricated official SLA or deadline.
		log.Printf("automatic dispatch SLA unavailable store=%s order=%s shipment=%s reason=%v",
			store, order.record.ID, order.record.ShipmentID, err)
		return &dispatchSLA{status: "unavailable", checkedAt: checkedAt}
	}
	if err != nil {
		return nil
	}
	return &result
}

// Called only inside the existing notification worker's fenced transaction,
// after checking scope and upserting the order. Never overwrite a newer SLA
// or attach a result to a replaced or now-terminal shipment.
func applyAutomaticDispatchSLA(ctx context.Context, tx orderWriter, store string, order notifiedOrder, result *dispatchSLA) error {
	if result == nil {
		return nil
	}
	// Optional persistence must not abort the fenced order transaction.
	if _, err := tx.Exec(ctx, "SAVEPOINT automatic_dispatch_sla"); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO app.meli_order_dispatch_sla
 (store_id,site_id,logistic_type,seller_id,order_id,shipment_id,sla_status,expected_date,checked_at)
 SELECT o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id,o.shipment_id,$7,$8,$9
 FROM app.meli_orders o WHERE o.store_id=$1::uuid AND o.site_id=$2 AND o.logistic_type=$3
 AND o.seller_id=$4 AND o.order_id=$5 AND o.shipment_id=$6 AND `+autoDispatchSLAPending+`
 ON CONFLICT (store_id,site_id,logistic_type,seller_id,order_id)
 DO UPDATE SET shipment_id=EXCLUDED.shipment_id,sla_status=EXCLUDED.sla_status,
 expected_date=EXCLUDED.expected_date,checked_at=EXCLUDED.checked_at
 WHERE meli_order_dispatch_sla.checked_at<=EXCLUDED.checked_at`,
		store, order.scope.Site, order.scope.Logistic, order.seller, order.record.ID,
		order.record.ShipmentID, result.status, result.cutoff, result.checkedAt)
	if err != nil {
		if _, rollbackErr := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT automatic_dispatch_sla"); rollbackErr != nil {
			return rollbackErr
		}
		// SQLSTATE/type are sufficient for diagnosis without logging database details or credentials.
		var state interface{ SQLState() string }
		code := "unknown"
		if errors.As(err, &state) {
			code = state.SQLState()
		}
		log.Printf("automatic dispatch SLA observation not saved store=%s order=%s shipment=%s sqlstate=%s error_type=%T",
			store, order.record.ID, order.record.ShipmentID, code, err)
	}
	_, err = tx.Exec(ctx, "RELEASE SAVEPOINT automatic_dispatch_sla")
	return err
}
