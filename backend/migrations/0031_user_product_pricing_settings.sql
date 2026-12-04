-- Account-scoped product pricing configuration. Calculation wiring is added
-- separately after the packaging-fee charging unit is confirmed.
CREATE TABLE IF NOT EXISTS app.user_product_pricing_settings (
    owner_user_id uuid PRIMARY KEY REFERENCES app.users(id) ON DELETE CASCADE,
    package_fee_cny numeric(16,4) NOT NULL DEFAULT 0
        CHECK (package_fee_cny >= 0 AND package_fee_cny < 1000000000000),
    fx_mode text NOT NULL DEFAULT 'auto'
        CHECK (fx_mode IN ('auto', 'manual')),
    manual_fx_rate numeric(10,6)
        CHECK (manual_fx_rate IS NULL OR (manual_fx_rate > 0 AND manual_fx_rate < 10000)),
    tiers jsonb NOT NULL DEFAULT '[]'::jsonb
        CHECK (jsonb_typeof(tiers) = 'array'),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE app.user_product_pricing_settings ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.user_product_pricing_settings FROM PUBLIC;

COMMENT ON TABLE app.user_product_pricing_settings IS
    'Per-user product pricing configuration; access only through authenticated Go API.';

COMMENT ON COLUMN app.user_product_pricing_settings.tiers IS
    'Ordered continuous purchase-cost tiers; lower inclusive, upper exclusive; final tier has no upper bound.';
