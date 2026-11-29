-- FIN-02A: independently collected billing estimates, not confirmation or settlement.
-- Packing cost is an explicit owner input independent of the net source.
ALTER TABLE app.meli_orders
    ADD COLUMN IF NOT EXISTS expected_profit_billing_estimate jsonb
    CHECK (expected_profit_billing_estimate IS NULL OR jsonb_typeof(expected_profit_billing_estimate) = 'object'),
    ADD COLUMN IF NOT EXISTS expected_profit_billing_attempt jsonb
    CHECK (expected_profit_billing_attempt IS NULL OR jsonb_typeof(expected_profit_billing_attempt) = 'object'),
    ADD COLUMN IF NOT EXISTS packing_cost_cny numeric
    CHECK (packing_cost_cny IS NULL OR (
        packing_cost_cny >= 0 AND packing_cost_cny < 1000000000000
        AND packing_cost_cny = trunc(packing_cost_cny, 2)
    ));

-- Bound the per-order local sharing veto in both detail and dashboard reads.
CREATE INDEX IF NOT EXISTS meli_orders_profit_pack_idx ON app.meli_orders (store_id, pack_id);
CREATE INDEX IF NOT EXISTS meli_orders_profit_shipment_idx ON app.meli_orders (store_id, shipment_id);
