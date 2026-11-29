-- FIN-02B: separate Seller Center order-net confirmation from expected-profit inputs.
-- The existing per-order extra-cost column represented the packing cost. Rename it
-- without rewriting values so FIN-02A and FIN-02B share the same real packing cost.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema='app' AND table_name='meli_orders'
          AND column_name='expected_profit_extra_cny'
    ) AND NOT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema='app' AND table_name='meli_orders'
          AND column_name='packing_cost_cny'
    ) THEN
        ALTER TABLE app.meli_orders
            RENAME COLUMN expected_profit_extra_cny TO packing_cost_cny;
    END IF;
END $$;

ALTER TABLE app.meli_orders
    ADD COLUMN IF NOT EXISTS order_profit_confirmation jsonb
    CHECK (order_profit_confirmation IS NULL OR jsonb_typeof(order_profit_confirmation) = 'object');
