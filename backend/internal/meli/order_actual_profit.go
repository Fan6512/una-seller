package meli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrOrderProfitInvalid  = errors.New("invalid order profit input")
	ErrOrderProfitConflict = errors.New("order profit revision changed")
)

const orderProfitEligible = `COALESCE((` + expectedProfitEstimateEligible + `) AND o.currency_id='USD',false)`

// The revision binds the confirmed Seller Center amount, current procurement
// row, packing cost and locked order-day FX. A concurrent edit cannot silently
// overwrite any of those inputs.
const orderProfitRevision = `encode(sha256(convert_to(jsonb_build_array(
	` + expectedProfitEvidence + `,o.order_profit_confirmation,o.packing_cost_cny,
	(SELECT jsonb_build_array(p.purchase_order_id,p.cost_cny,p.updated_at)
	 FROM app.meli_order_purchases p
	 WHERE (p.store_id,p.site_id,p.logistic_type,p.seller_id,p.order_id)=
	 (o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)),
	(SELECT jsonb_build_array(f.locked_rate,f.source,f.observation_day)
	 FROM app.daily_usd_cny_rates f
	 WHERE f.accounting_day=(o.date_created AT TIME ZONE 'Asia/Shanghai')::date)
)::text,'UTF8')),'hex')`

const orderProfitFields = `o.date_created,` + orderProfitEligible + `,` +
	expectedProfitEvidence + `,` + orderProfitRevision + `,
	o.order_profit_confirmation,trim_scale(o.packing_cost_cny)::text,
	trim_scale(p.cost_cny)::text,f.locked_rate::text,f.source,f.observation_day::text`

type orderProfitConfirmation struct {
	NetUSD     string    `json:"net_usd"`
	Source     string    `json:"source"`
	ObservedAt time.Time `json:"observed_at"`
	Evidence   string    `json:"evidence"`
}

type OrderProfit struct {
	Day             string                  `json:"day"`
	Revision        string                  `json:"revision"`
	CanEdit         bool                    `json:"can_edit"`
	HasConfirmation bool                    `json:"has_confirmation"`
	Reason          string                  `json:"reason"`
	NetUSD          *string                 `json:"net_usd"`
	NetSource       string                  `json:"net_source,omitempty"`
	NetObservedAt   *time.Time              `json:"net_observed_at,omitempty"`
	PurchaseCNY     *string                 `json:"purchase_cny"`
	PackingCostCNY  *string                 `json:"packing_cost_cny"`
	FX              *ProfitFXRate           `json:"fx"`
	Profit          *OrderProfitCalculation `json:"profit"`
}

type orderProfitInput struct {
	created                time.Time
	eligible               bool
	evidence, revision     string
	confirmation           []byte
	packing, purchase      sql.NullString
	rate, source, observed sql.NullString
}

func (i *orderProfitInput) scanArgs() []any {
	return []any{&i.created, &i.eligible, &i.evidence, &i.revision, &i.confirmation,
		&i.packing, &i.purchase, &i.rate, &i.source, &i.observed}
}

func (i orderProfitInput) result() OrderProfit {
	day, _, _ := salesDay(i.created)
	out := OrderProfit{
		Day: day, Revision: i.revision, CanEdit: i.eligible,
		HasConfirmation: len(i.confirmation) > 0, Reason: "net_unconfirmed",
	}
	if i.packing.Valid && purchaseCostPattern.MatchString(i.packing.String) {
		out.PackingCostCNY = &i.packing.String
	}
	if i.purchase.Valid && purchaseCostPattern.MatchString(i.purchase.String) {
		out.PurchaseCNY = &i.purchase.String
	}
	if i.rate.Valid && i.source.Valid && i.observed.Valid {
		observed, err := time.Parse(dailyFXDateFormat, i.observed.String)
		if err == nil && i.source.String == dailyFXSource && fxRatePattern.MatchString(i.rate.String) {
			out.FX = &ProfitFXRate{CNYPerUSD: i.rate.String, Source: i.source.String, AsOf: observed}
		}
	}
	if !i.eligible {
		out.Reason = "order_or_scope_unavailable"
		return out
	}
	if len(i.confirmation) == 0 {
		return out
	}
	var confirmation orderProfitConfirmation
	if json.Unmarshal(i.confirmation, &confirmation) != nil ||
		confirmation.Evidence != i.evidence ||
		confirmation.Source != OrderProfitNetSellerCenter ||
		confirmation.ObservedAt.IsZero() ||
		!moneyUSDPattern.MatchString(confirmation.NetUSD) {
		out.Reason = "net_stale"
		return out
	}
	out.NetUSD, out.NetSource, out.NetObservedAt = &confirmation.NetUSD, confirmation.Source, &confirmation.ObservedAt
	if out.PurchaseCNY == nil {
		out.Reason = "purchase_missing"
		return out
	}
	if out.PackingCostCNY == nil {
		out.Reason = "packing_missing"
		return out
	}
	if out.FX == nil {
		out.Reason = "fx_missing"
		return out
	}
	profit, err := CalculateOrderProfit(
		ConfirmedOrderProfitUSDNet{Amount: confirmation.NetUSD, Source: confirmation.Source, ObservedAt: confirmation.ObservedAt},
		*out.FX, *out.PurchaseCNY, *out.PackingCostCNY)
	if err != nil {
		out.Reason = "inputs_invalid"
		return out
	}
	out.Profit, out.Reason = &profit, "ready"
	return out
}

func (s *Service) GetOrderProfit(ctx context.Context, owner, store string, scope OrderScope, orderID string) (OrderProfit, error) {
	if !validExpectedProfitScope(owner, store, scope, orderID) {
		return OrderProfit{}, ErrOrderProfitInvalid
	}
	var input orderProfitInput
	err := s.db.QueryRow(ctx, `SELECT `+orderProfitFields+`
	FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
	`+expectedProfitJoins+` WHERE `+expectedProfitScope,
		store, owner, scope.Site, scope.Logistic, orderID).Scan(input.scanArgs()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return OrderProfit{}, ErrOrderNotFound
	}
	if err != nil {
		return OrderProfit{}, err
	}
	return input.result(), nil
}

// SaveOrderProfit is an explicit owner action. A blank net leaves the current
// confirmation untouched; a blank packing cost leaves the current cost intact.
// Zero must be entered as "0". clearNet only clears the Seller Center net.
func (s *Service) SaveOrderProfit(ctx context.Context, owner, store string, scope OrderScope,
	orderID, revision, netUSD, packingCostCNY string, clearNet, confirmed bool) (OrderProfit, error) {
	if !validExpectedProfitScope(owner, store, scope, orderID) ||
		!profitRevisionPattern.MatchString(revision) ||
		(netUSD == "" && packingCostCNY == "" && !clearNet) ||
		(clearNet && netUSD != "") ||
		(netUSD != "" && (!confirmed || !moneyUSDPattern.MatchString(netUSD))) ||
		(packingCostCNY != "" && !purchaseCostPattern.MatchString(packingCostCNY)) {
		return OrderProfit{}, ErrOrderProfitInvalid
	}
	if err := s.requireStoreAction(ctx, owner, store, storeManualBusinessChange, false); err != nil {
		return OrderProfit{}, err
	}
	var id string
	err := s.db.QueryRow(ctx, `WITH authorized AS (
		SELECT c.* FROM app.meli_store_connections c
		WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid AND c.operations_enabled AND NOT c.read_only_protection FOR SHARE
	)
	UPDATE app.meli_orders o SET
		order_profit_confirmation=CASE
			WHEN $8::boolean THEN NULL
			WHEN $7::text<>'' THEN jsonb_build_object(
				'net_usd',$7::text,'source',$10::text,
				'observed_at',to_jsonb(clock_timestamp()),'evidence',`+expectedProfitEvidence+`)
			ELSE o.order_profit_confirmation END,
		packing_cost_cny=CASE WHEN $9::text<>'' THEN NULLIF($9,'')::numeric ELSE o.packing_cost_cny END
	FROM authorized c
	WHERE o.store_id=c.id AND `+expectedProfitScope+`
	AND `+orderProfitRevision+`=$6 AND `+orderProfitEligible+`
	RETURNING o.order_id`,
		store, owner, scope.Site, scope.Logistic, orderID, revision, netUSD, clearNet, packingCostCNY, OrderProfitNetSellerCenter).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return OrderProfit{}, ErrOrderProfitConflict
	}
	if err != nil {
		return OrderProfit{}, err
	}
	return s.GetOrderProfit(ctx, owner, store, scope, orderID)
}
