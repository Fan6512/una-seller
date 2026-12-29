package meli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
)

var profitRevisionPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Both single-order reads and dashboard aggregation use the same inputs.
// No live provider requests in either path.
const financialOrderItems = `CASE WHEN jsonb_typeof(o.order_items)='array' THEN (
	SELECT COALESCE(jsonb_agg(CASE WHEN jsonb_typeof(line.value)='object'
		THEN line.value-'image_url' ELSE line.value END ORDER BY line.ordinality),'[]'::jsonb)
	FROM jsonb_array_elements(o.order_items) WITH ORDINALITY AS line(value,ordinality)
	) ELSE o.order_items END`

// V2 excludes only the local display image. Keep all other fields, including
// unknown fields, item identity, quantity, price, currency and provider revision.
// Migration 0036 rebinds only provable V1 evidence before V2 writers start.
const expectedProfitEvidence = `encode(sha256(convert_to(jsonb_build_array(
	'finance-v2'::text,o.store_id,c.seller_id,o.site_id,o.logistic_type,o.seller_id,o.order_id,o.status,
	o.pack_id,o.shipment_id,extract(epoch from o.date_created),extract(epoch from o.last_updated),
	o.currency_id,o.total_amount,` + financialOrderItems + `,
	o.billing_snapshot->'shipment_id',(o.billing_snapshot->'preview')-'checked_at'
	)::text,'UTF8')),'hex')`
const expectedProfitRevision = `encode(sha256(convert_to(jsonb_build_array(
	` + expectedProfitEvidence + `,o.expected_profit_confirmation,o.expected_profit_billing_estimate,o.packing_cost_cny)::text,'UTF8')),'hex')`
const expectedProfitEligible = `COALESCE(o.status='paid'
	AND o.billing_snapshot->>'shipment_id'=COALESCE(o.shipment_id,'')
	AND o.billing_snapshot->'preview'->>'order_id'=o.order_id
	AND o.billing_snapshot->'preview'->>'available'='true'
	AND o.billing_snapshot->'preview'->>'checked_at' IS NOT NULL,false)`

// A known shared local Pack or shipment always blocks the estimate. A local
// singleton is a veto check only, not affirmative official membership proof.
const expectedProfitEstimateEligible = `COALESCE(o.status='paid' AND o.site_id IN ('MLB','MLM')
	AND o.logistic_type='remote' AND COALESCE(o.pack_id,'')<>'' AND COALESCE(o.shipment_id,'')<>''
	AND (SELECT count(DISTINCT m.value->>'user_id') FROM jsonb_array_elements(c.marketplaces) m(value)
		WHERE m.value->>'site_id'=o.site_id AND m.value->>'logistic_type'=o.logistic_type)=1
	AND (SELECT count(*) FROM app.meli_orders other WHERE other.store_id=o.store_id
		AND other.pack_id=o.pack_id)=1
	AND (SELECT count(*) FROM app.meli_orders other WHERE other.store_id=o.store_id
		AND other.shipment_id=o.shipment_id)=1,false)`

// Keep the original billing-snapshot path, but restore manual Seller Center
// expected-net confirmation for the former FIN-02B single-order USD scope.
// Local Pack/Shipment uniqueness is a scope guard, not official membership proof.
const expectedProfitManualConfirmEligible = `COALESCE(` + expectedProfitEligible + ` OR (` + expectedProfitEstimateEligible + ` AND o.currency_id='USD'),false)`
const expectedProfitFields = `o.date_created,` + expectedProfitEligible + `,` + expectedProfitManualConfirmEligible + `,` +
	expectedProfitEstimateEligible + `,` + expectedProfitEvidence + `,` + expectedProfitRevision + `,
	o.expected_profit_confirmation,o.expected_profit_billing_estimate,o.expected_profit_billing_attempt,
	trim_scale(o.packing_cost_cny)::text,trim_scale(p.cost_cny)::text,f.locked_rate::text,f.source,f.observation_day::text`
const expectedProfitJoins = `LEFT JOIN app.meli_order_purchases p ON
	(p.store_id,p.site_id,p.logistic_type,p.seller_id,p.order_id)=
	(o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)` + expectedProfitFXJoin
const expectedProfitFXJoin = `
	LEFT JOIN app.daily_usd_cny_rates f ON f.accounting_day=(o.date_created AT TIME ZONE 'Asia/Shanghai')::date`

// Require exactly one current child identity for single-order operations.
const expectedProfitOwnerScope = `c.id=$1::uuid AND c.owner_user_id=$2::uuid
	AND c.status='connected' AND c.marketplaces_status='verified'
	AND (SELECT count(DISTINCT m.value->>'user_id') FROM jsonb_array_elements(c.marketplaces) m(value)
		WHERE m.value->>'site_id'=$3 AND m.value->>'logistic_type'=$4)=1
	AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m(value)
		WHERE m.value->>'site_id'=o.site_id AND m.value->>'logistic_type'=o.logistic_type
		AND m.value->>'user_id'=o.seller_id)
	AND o.site_id=$3 AND o.logistic_type=$4`
const expectedProfitScope = expectedProfitOwnerScope + ` AND o.order_id=$5`

type expectedProfitConfirmation struct {
	NetUSD         string    `json:"net_usd"`
	PackingCostCNY string    `json:"packing_cost_cny"`
	ExtraCNY       string    `json:"extra_cny,omitempty"` // legacy client compatibility
	Source         string    `json:"source"`
	ObservedAt     time.Time `json:"observed_at"`
	Evidence       string    `json:"evidence"`
}

type storedBillingEstimate struct {
	BillingEstimatedUSDNet
	Evidence          string                      `json:"evidence"`
	Calculation       *billingEstimateCalculation `json:"calculation"`
	CalculationSHA256 string                      `json:"calculation_sha256"`
}

type OrderExpectedProfit struct {
	Day               string                  `json:"day"`
	Revision          string                  `json:"revision"`
	CanConfirm        bool                    `json:"can_confirm"`
	HasConfirmation   bool                    `json:"has_confirmation"`
	CanSetPackingCost bool                    `json:"can_set_packing_cost"`
	CanSetExtraCost   bool                    `json:"can_set_extra_cost,omitempty"` // legacy client compatibility
	NetSource         string                  `json:"net_source,omitempty"`
	NetRisk           string                  `json:"net_risk,omitempty"`
	NetObservedAt     *time.Time              `json:"net_observed_at,omitempty"`
	CollectionReason  string                  `json:"collection_reason,omitempty"`
	Reason            string                  `json:"reason"`
	NetUSD            *string                 `json:"net_usd"`
	PackingCostCNY    *string                 `json:"packing_cost_cny"`
	ExtraCNY          *string                 `json:"extra_cny,omitempty"` // legacy client compatibility
	PurchaseCNY       *string                 `json:"purchase_cny"`
	FX                *ProfitFXRate           `json:"fx"`
	Profit            *ExpectedOrderProfitUSD `json:"profit"`
}

type expectedProfitInput struct {
	created                                           time.Time
	eligible, manualConfirmEligible, estimateEligible bool
	evidence, revision                                string
	confirmation, estimate, attempt                   []byte
	packing, purchase, rate, source                   sql.NullString
	observation                                       sql.NullString
}

func (i *expectedProfitInput) scanArgs() []any {
	return []any{&i.created, &i.eligible, &i.manualConfirmEligible, &i.estimateEligible, &i.evidence, &i.revision,
		&i.confirmation, &i.estimate, &i.attempt, &i.packing, &i.purchase, &i.rate, &i.source, &i.observation}
}

func (i expectedProfitInput) result() OrderExpectedProfit {
	day, _, _ := salesDay(i.created)
	out := OrderExpectedProfit{Day: day, Revision: i.revision, CanConfirm: i.manualConfirmEligible,
		HasConfirmation:   len(i.confirmation) > 0,
		CanSetPackingCost: i.eligible || i.estimateEligible,
		CanSetExtraCost:   i.eligible || i.estimateEligible, Reason: "net_unconfirmed"}
	if i.packing.Valid && purchaseCostPattern.MatchString(i.packing.String) {
		out.PackingCostCNY, out.ExtraCNY = &i.packing.String, &i.packing.String
	}
	if i.purchase.Valid && purchaseCostPattern.MatchString(i.purchase.String) {
		out.PurchaseCNY = &i.purchase.String
	}
	if i.rate.Valid && i.source.Valid && i.observation.Valid {
		observed, err := time.Parse(dailyFXDateFormat, i.observation.String)
		if err == nil && i.source.String == dailyFXSource && fxRatePattern.MatchString(i.rate.String) {
			out.FX = &ProfitFXRate{CNYPerUSD: i.rate.String, Source: i.source.String, AsOf: observed}
		}
	}
	if !i.eligible && !i.estimateEligible {
		out.Reason = "order_or_billing_unavailable"
		return out
	}
	var c expectedProfitConfirmation
	var e storedBillingEstimate
	if i.manualConfirmEligible && len(i.confirmation) > 0 {
		if json.Unmarshal(i.confirmation, &c) == nil {
			packing := c.PackingCostCNY
			if packing == "" {
				packing = c.ExtraCNY
			}
			if c.Evidence == i.evidence && c.Source == ExpectedNetSellerCenter && !c.ObservedAt.IsZero() &&
				moneyUSDPattern.MatchString(c.NetUSD) && (packing == "" || purchaseCostPattern.MatchString(packing)) {
				out.NetUSD, out.NetSource, out.NetObservedAt = &c.NetUSD, c.Source, &c.ObservedAt
				if out.PackingCostCNY == nil && packing != "" {
					out.PackingCostCNY, out.ExtraCNY = &packing, &packing
				}
			} else {
				out.Reason = "confirmation_stale"
			}
		} else {
			out.Reason = "confirmation_stale"
		}
	}
	if out.NetUSD == nil && i.estimateEligible && len(i.estimate) > 0 {
		if json.Unmarshal(i.estimate, &e) == nil && e.Evidence == i.evidence &&
			e.Source == ExpectedNetBillingEstimate && !e.ObservedAt.IsZero() &&
			(e.Risk == "" || e.Risk == BillingEstimateShipmentUnknown) &&
			moneyUSDPattern.MatchString(e.Amount) && e.calculationValid() {
			out.NetUSD, out.NetSource, out.NetRisk, out.NetObservedAt = &e.Amount, e.Source, e.Risk, &e.ObservedAt
		} else if out.Reason != "confirmation_stale" {
			out.Reason = "estimate_stale"
		}
	}
	if out.NetUSD == nil {
		var attempt struct {
			Evidence string `json:"evidence"`
			State    string `json:"state"`
			Reason   string `json:"reason"`
		}
		if json.Unmarshal(i.attempt, &attempt) == nil && attempt.Evidence == i.evidence && attempt.State == "review" {
			out.Reason, out.CollectionReason = "billing_review", attempt.Reason
		}
		return out
	}
	if out.PurchaseCNY == nil {
		out.Reason = "purchase_missing"
		return out
	}
	if out.FX == nil {
		out.Reason = "fx_missing"
		return out
	}
	if out.PackingCostCNY == nil {
		out.Reason = "packing_missing"
		return out
	}
	var value ExpectedOrderProfitUSD
	var err error
	if out.NetSource == ExpectedNetBillingEstimate {
		value, err = EstimateProfitFromBillingNet(e.BillingEstimatedUSDNet, *out.FX, *out.PurchaseCNY, *out.PackingCostCNY)
	} else {
		value, err = EstimateProfitFromExpectedNet(ConfirmedExpectedUSDNet{Amount: c.NetUSD, Source: c.Source, ObservedAt: c.ObservedAt},
			*out.FX, *out.PurchaseCNY, *out.PackingCostCNY)
	}
	if err != nil {
		out.Reason = "inputs_invalid"
		return out
	}
	out.Profit, out.Reason = &value, "ready"
	if out.NetSource == ExpectedNetBillingEstimate {
		out.Reason = "ready_estimate"
	}
	return out
}

func validExpectedProfitScope(owner, store string, scope OrderScope, orderID string) bool {
	return validUUID(owner) && validUUID(store) && orderScopeValid(scope) && billingIDsValid([]string{orderID})
}

func (s *Service) GetExpectedOrderProfit(ctx context.Context, owner, store string, scope OrderScope, orderID string) (OrderExpectedProfit, error) {
	if !validExpectedProfitScope(owner, store, scope, orderID) {
		return OrderExpectedProfit{}, ErrOrderBillingInvalid
	}
	var input expectedProfitInput
	err := s.db.QueryRow(ctx, `SELECT `+expectedProfitFields+`
	FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
	`+expectedProfitJoins+` WHERE `+expectedProfitScope,
		store, owner, scope.Site, scope.Logistic, orderID).Scan(input.scanArgs()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return OrderExpectedProfit{}, ErrOrderNotFound
	}
	if err != nil {
		return OrderExpectedProfit{}, err
	}
	return input.result(), nil
}

// ConfirmExpectedOrderProfit records an explicit owner attestation of the
// order-level USD expected net read in Seller Center, not an official write.
// The CAS revision binds the full current order and previous confirmation.
func (s *Service) ConfirmExpectedOrderProfit(ctx context.Context, owner, store string, scope OrderScope, orderID, revision, netUSD, packingCostCNY string, clear bool) (OrderExpectedProfit, error) {
	if !validExpectedProfitScope(owner, store, scope, orderID) || !profitRevisionPattern.MatchString(revision) ||
		(clear && (netUSD != "" || packingCostCNY != "")) ||
		(!clear && (!moneyUSDPattern.MatchString(netUSD) || !purchaseCostPattern.MatchString(packingCostCNY))) {
		return OrderExpectedProfit{}, ErrOrderBillingInvalid
	}
	if err := s.requireStoreAction(ctx, owner, store, storeManualBusinessChange, false); err != nil {
		return OrderExpectedProfit{}, err
	}
	// Lock the connection; the UPDATE rechecks evidence and revision.
	var id string
	err := s.db.QueryRow(ctx, `WITH authorized AS (
		SELECT c.* FROM app.meli_store_connections c
		WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid AND c.operations_enabled AND NOT c.read_only_protection FOR SHARE
	)
	UPDATE app.meli_orders o SET expected_profit_confirmation=CASE WHEN $9::boolean THEN NULL ELSE
		jsonb_build_object('net_usd',$7::text,'packing_cost_cny',$8::text,'extra_cny',$8::text,'source',$10::text,
		'observed_at',to_jsonb(clock_timestamp()),'evidence',`+expectedProfitEvidence+`) END,
		packing_cost_cny=CASE WHEN $9::boolean THEN o.packing_cost_cny ELSE NULLIF($8,'')::numeric END
	FROM authorized c WHERE o.store_id=c.id AND `+expectedProfitScope+`
	AND `+expectedProfitRevision+`=$6 AND ($9::boolean OR `+expectedProfitManualConfirmEligible+`)
	RETURNING o.order_id`, store, owner, scope.Site, scope.Logistic, orderID, revision, netUSD, packingCostCNY, clear, ExpectedNetSellerCenter).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return OrderExpectedProfit{}, ErrOrderAuthorizationChanged
	}
	if err != nil {
		return OrderExpectedProfit{}, err
	}
	return s.GetExpectedOrderProfit(ctx, owner, store, scope, orderID)
}

// SetExpectedProfitPackingCost records the order's packaging cost without
// asserting a platform net. It uses the same owner scope and CAS as confirmation.
func (s *Service) SetExpectedProfitPackingCost(ctx context.Context, owner, store string, scope OrderScope, orderID, revision, packingCostCNY string) (OrderExpectedProfit, error) {
	if !validExpectedProfitScope(owner, store, scope, orderID) || !profitRevisionPattern.MatchString(revision) ||
		!purchaseCostPattern.MatchString(packingCostCNY) {
		return OrderExpectedProfit{}, ErrOrderBillingInvalid
	}
	if err := s.requireStoreAction(ctx, owner, store, storeManualBusinessChange, false); err != nil {
		return OrderExpectedProfit{}, err
	}
	var id string
	err := s.db.QueryRow(ctx, `WITH authorized AS (
		SELECT c.* FROM app.meli_store_connections c
		WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid AND c.operations_enabled AND NOT c.read_only_protection FOR SHARE
	)
	UPDATE app.meli_orders o SET packing_cost_cny=$7::numeric
	FROM authorized c WHERE o.store_id=c.id AND `+expectedProfitScope+`
	AND `+expectedProfitRevision+`=$6 AND (`+expectedProfitEligible+` OR `+expectedProfitEstimateEligible+`)
	RETURNING o.order_id`, store, owner, scope.Site, scope.Logistic, orderID, revision, packingCostCNY).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return OrderExpectedProfit{}, ErrOrderAuthorizationChanged
	}
	if err != nil {
		return OrderExpectedProfit{}, err
	}
	return s.GetExpectedOrderProfit(ctx, owner, store, scope, orderID)
}

// SetExpectedProfitExtraCost is retained for older internal callers. New code
// and API surfaces use the explicit packing-cost name.
func (s *Service) SetExpectedProfitExtraCost(ctx context.Context, owner, store string, scope OrderScope, orderID, revision, costCNY string) (OrderExpectedProfit, error) {
	return s.SetExpectedProfitPackingCost(ctx, owner, store, scope, orderID, revision, costCNY)
}
