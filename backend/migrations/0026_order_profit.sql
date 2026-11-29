-- FIN-02B: separate Seller Center order-net confirmation from expected-profit inputs.
-- Older deployments stored packing cost in expected_profit_extra_cny. Copy it
-- into the canonical packing_cost_cny field before dropping the legacy column.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema='app' AND table_name='meli_orders'
          AND column_name='expected_profit_extra_cny'
    ) AND EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema='app' AND table_name='meli_orders'
          AND column_name='packing_cost_cny'
    ) THEN
        UPDATE app.meli_orders
        SET packing_cost_cny=COALESCE(packing_cost_cny,expected_profit_extra_cny)
        WHERE expected_profit_extra_cny IS NOT NULL;
        ALTER TABLE app.meli_orders DROP COLUMN expected_profit_extra_cny;
    ELSIF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema='app' AND table_name='meli_orders'
          AND column_name='expected_profit_extra_cny'
    ) THEN
        ALTER TABLE app.meli_orders
            RENAME COLUMN expected_profit_extra_cny TO packing_cost_cny;
    END IF;
END $$;

ALTER TABLE app.meli_orders
    ADD COLUMN IF NOT EXISTS order_profit_confirmation jsonb
    CHECK (order_profit_confirmation IS NULL OR jsonb_typeof(order_profit_confirmation) = 'object');
