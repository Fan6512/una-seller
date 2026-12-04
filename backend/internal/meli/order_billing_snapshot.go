package meli

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// storedOrderBilling retains only the already-sanitized preview, with its
// shipment identity and refresh start timestamp for late-response protection.
type storedOrderBilling struct {
	ShipmentID string              `json:"shipment_id"`
	StartedAt  time.Time           `json:"started_at"`
	Preview    BillingOrderPreview `json:"preview"`
}

func (s *Service) saveOrderBillingSnapshot(ctx context.Context, owner, store string, scope OrderScope,
	child, seller, shipment string, startedAt time.Time, item BillingOrderPreview) (BillingOrderPreview, error) {
	checkedAt := time.Now().UTC()
	item.CheckedAt = &checkedAt
	data, err := json.Marshal(storedOrderBilling{ShipmentID: shipment, StartedAt: startedAt, Preview: item})
	if err != nil {
		return BillingOrderPreview{}, err
	}
	// Lock the verified connection and order before capturing the old evidence.
	// The snapshot and any automatic-estimate rebind must commit together.
	// No provider I/O is performed while these locks are held.
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return BillingOrderPreview{}, err
	}
	defer tx.Rollback(ctx)
	var oldEvidence, pack string
	var estimateRaw, attemptRaw []byte
	var eligible bool
	err = tx.QueryRow(ctx, `WITH authorized AS (
 SELECT c.* FROM app.meli_store_connections c
 WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid
   AND c.status='connected' AND c.marketplaces_status='verified' AND c.seller_id=$8
   AND EXISTS (
     SELECT 1 FROM jsonb_array_elements(c.marketplaces) AS m(value)
     WHERE m.value->>'site_id'=$3 AND m.value->>'logistic_type'=$4 AND m.value->>'user_id'=$5
   )
 FOR SHARE
)
SELECT `+expectedProfitEvidence+`,COALESCE(o.pack_id,''),o.expected_profit_billing_estimate,
 o.expected_profit_billing_attempt,(`+expectedProfitEstimateEligible+` AND o.expected_profit_confirmation IS NULL)
FROM authorized c JOIN app.meli_orders o ON o.store_id=c.id
WHERE o.site_id=$3 AND o.logistic_type=$4 AND o.seller_id=$5
 AND o.order_id=$6 AND COALESCE(o.shipment_id,'')=$7
FOR UPDATE OF o`,
		store, owner, scope.Site, scope.Logistic, child, item.OrderID, shipment, seller).
		Scan(&oldEvidence, &pack, &estimateRaw, &attemptRaw, &eligible)
	if errors.Is(err, pgx.ErrNoRows) {
		return BillingOrderPreview{}, ErrOrderAuthorizationChanged
	}
	if err != nil {
		return BillingOrderPreview{}, err
	}

	// Older in-flight requests must not overwrite newer successful snapshots.
	// Compare the actual saved preview, never a rejected late response.
	var saved []byte
	var newEvidence string
	err = tx.QueryRow(ctx, `UPDATE app.meli_orders o SET billing_snapshot=CASE
 WHEN o.billing_snapshot->>'shipment_id'=$6
   AND (o.billing_snapshot->>'started_at')::timestamptz >= $8::timestamptz
 THEN o.billing_snapshot ELSE $7::jsonb END
FROM app.meli_store_connections c
WHERE o.store_id=c.id AND o.store_id=$1::uuid AND o.site_id=$2 AND o.logistic_type=$3
 AND o.seller_id=$4 AND o.order_id=$5 AND COALESCE(o.shipment_id,'')=$6
RETURNING o.billing_snapshot,`+expectedProfitEvidence,
		store, scope.Site, scope.Logistic, child, item.OrderID, shipment, data, startedAt).
		Scan(&saved, &newEvidence)
	if err != nil {
		return BillingOrderPreview{}, err
	}
	var snapshot storedOrderBilling
	if err := json.Unmarshal(saved, &snapshot); err != nil || snapshot.Preview.OrderID != item.OrderID ||
		!snapshot.Preview.Available || snapshot.Preview.CheckedAt == nil || snapshot.ShipmentID != shipment {
		return BillingOrderPreview{}, ErrOrderInvalidResponse
	}
	if eligible && oldEvidence != newEvidence &&
		billingEstimateCanRebind(estimateRaw, attemptRaw, oldEvidence, scope, item.OrderID, pack, shipment) {
		// The existing full fingerprint is an invalidation/CAS anchor. A fresh
		// Collector read need not have populated the separate manual cache.
		// Move that anchor only when the newly saved preview is exactly the
		// digest-verified calculation input (ignoring checked_at alone).
		// Preserve amounts, risk, observation/verification times and budgets.
		// Never revive a stale estimate or rebind a manual/actual confirmation.
		_, err = tx.Exec(ctx, `UPDATE app.meli_orders o SET
 expected_profit_billing_estimate=jsonb_set(o.expected_profit_billing_estimate,'{evidence}',to_jsonb($6::text),false),
 expected_profit_billing_attempt=jsonb_set(o.expected_profit_billing_attempt,'{evidence}',to_jsonb($6::text),false)
FROM app.meli_store_connections c WHERE o.store_id=c.id AND `+expectedProfitScope+`
 AND o.expected_profit_confirmation IS NULL AND `+expectedProfitEstimateEligible+`
 AND `+expectedProfitEvidence+`=$6
 AND o.expected_profit_billing_estimate->>'evidence'=$7
 AND o.expected_profit_billing_attempt->>'evidence'=$7
 AND ((o.billing_snapshot->'preview')-'checked_at') =
     ((o.expected_profit_billing_estimate->'calculation'->'billing')-'checked_at')`,
			store, owner, scope.Site, scope.Logistic, item.OrderID, newEvidence, oldEvidence)
		if err != nil {
			return BillingOrderPreview{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return BillingOrderPreview{}, err
	}
	return snapshot.Preview, nil
}

// Only a previously current, successfully completed V3 estimate may move its
// cache anchor. The SQL write independently checks exact JSONB preview equality
// and current authorization/local singleton gates under the order-row lock.
func billingEstimateCanRebind(estimateRaw, attemptRaw []byte, evidence string, scope OrderScope, order, pack, shipment string) bool {
	var e storedBillingEstimate
	var a billingCollectionAttempt
	if json.Unmarshal(estimateRaw, &e) != nil || json.Unmarshal(attemptRaw, &a) != nil ||
		e.Evidence != evidence || a.Evidence != evidence ||
		a.Algorithm != billingEstimateAlgorithmVersion || a.State != "done" ||
		e.Source != ExpectedNetBillingEstimate || e.ObservedAt.IsZero() ||
		(e.Risk != "" && e.Risk != BillingEstimateShipmentUnknown) ||
		!moneyUSDPattern.MatchString(e.Amount) || !e.calculationValid() {
		return false
	}
	c := e.Calculation
	return c.Scope == scope && c.OrderID == order && c.PackID == pack && c.ShipmentID == shipment &&
		c.Billing.OrderID == order && c.Billing.Available && c.Billing.CheckedAt != nil
}

// GetCachedOrderBilling performs only a scoped PostgreSQL read. No OAuth
// refresh, official request, or calculation of unverified net proceeds.
func (s *Service) GetCachedOrderBilling(ctx context.Context, owner, store string, scope OrderScope,
	orderID string) (BillingPreviewPage, error) {
	if !validUUID(store) || !validUUID(owner) || !orderScopeValid(scope) || !billingIDsValid([]string{orderID}) {
		return BillingPreviewPage{}, ErrOrderBillingInvalid
	}
	var saved []byte
	err := s.db.QueryRow(ctx, `WITH connection AS (`+orderConnection+`)
 SELECT CASE WHEN o.billing_snapshot->>'shipment_id'=COALESCE(o.shipment_id,'')
 THEN o.billing_snapshot ELSE NULL END
 FROM app.meli_orders o
 JOIN connection c ON c.id=o.store_id AND c.child_id=o.seller_id
 WHERE c.status='connected' AND o.site_id=$3 AND o.logistic_type=$4 AND o.order_id=$5`,
		store, owner, scope.Site, scope.Logistic, orderID).Scan(&saved)
	if errors.Is(err, pgx.ErrNoRows) {
		return BillingPreviewPage{}, ErrOrderNotFound
	}
	if err != nil {
		return BillingPreviewPage{}, err
	}
	if len(saved) == 0 {
		return BillingPreviewPage{Items: []BillingOrderPreview{{
			OrderID: orderID, Reconciliation: "not_cached",
			Payments: []BillingPayment{}, Taxes: []BillingTax{}, Charges: []BillingCharge{},
		}}}, nil
	}
	var snapshot storedOrderBilling
	if err := json.Unmarshal(saved, &snapshot); err != nil || snapshot.Preview.OrderID != orderID ||
		!snapshot.Preview.Available || snapshot.Preview.CheckedAt == nil {
		return BillingPreviewPage{}, ErrOrderInvalidResponse
	}
	return BillingPreviewPage{Items: []BillingOrderPreview{snapshot.Preview}}, nil
}
