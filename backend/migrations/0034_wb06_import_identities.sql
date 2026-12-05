-- WB-06 phase 2A. Identity claims belong to the UNA owner and CBT merchant,
-- independently of the lifetime of a store connection. Explicit copies do not
-- claim canonical identities. Deleting a product releases its claims.
CREATE UNIQUE INDEX IF NOT EXISTS own_products_id_owner_idx
    ON app.own_products(id, owner_user_id);

CREATE TABLE IF NOT EXISTS app.meli_import_identities (
    owner_user_id uuid NOT NULL,
    merchant_id text NOT NULL CHECK (merchant_id ~ '^[0-9]{1,30}$'),
    identity_kind text NOT NULL,
    identity_value text NOT NULL,
    own_product_id uuid NOT NULL,
    siteless_up_id text NOT NULL DEFAULT '',
    migration_evidence jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_user_id, merchant_id, identity_kind, identity_value),
    FOREIGN KEY (own_product_id, owner_user_id)
        REFERENCES app.own_products(id, owner_user_id) ON DELETE CASCADE,
    CHECK (
        (identity_kind IN ('legacy', 'cbt_parent') AND identity_value ~ '^CBT[0-9]{1,30}$') OR
        (identity_kind = 'family' AND identity_value ~ '^[0-9]{1,30}$') OR
        (identity_kind = 'siteless' AND identity_value ~ '^U[0-9]{1,30}$') OR
        (identity_kind = 'site_item' AND identity_value ~ '^[A-Z]{3}[0-9]{1,30}$' AND left(identity_value,3) <> 'CBT') OR
        (identity_kind = 'site_up' AND identity_value ~ '^[A-Z]{3}U[0-9]{1,30}$' AND left(identity_value,3) <> 'CBT')
    ),
    CHECK (
        (identity_kind IN ('legacy','family') AND siteless_up_id = '') OR
        (identity_kind = 'site_item' AND (siteless_up_id = '' OR siteless_up_id ~ '^U[0-9]{1,30}$')) OR
        (identity_kind = 'siteless' AND siteless_up_id = identity_value) OR
        (identity_kind IN ('cbt_parent','site_up') AND siteless_up_id ~ '^U[0-9]{1,30}$')
    ),
    CHECK (migration_evidence IS NULL OR
        (identity_kind = 'legacy' AND jsonb_typeof(migration_evidence) = 'object'))
);
-- One canonical product may retain several historical Legacy keys, but must
-- never acquire two current Family identities for the same merchant.
CREATE UNIQUE INDEX IF NOT EXISTS meli_import_one_family_idx
    ON app.meli_import_identities(owner_user_id, merchant_id, own_product_id)
    WHERE identity_kind = 'family';
-- Legacy and new CBT parents share the same global Item ID namespace.
CREATE UNIQUE INDEX IF NOT EXISTS meli_import_cbt_root_idx
    ON app.meli_import_identities(owner_user_id, merchant_id, identity_value)
    WHERE identity_kind IN ('legacy','cbt_parent');
CREATE INDEX IF NOT EXISTS meli_import_product_fk_idx
    ON app.meli_import_identities(own_product_id, owner_user_id);
ALTER TABLE app.meli_import_identities ENABLE ROW LEVEL SECURITY;
-- Private app schema; no anon/authenticated grants or policies.
