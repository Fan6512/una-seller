-- CS-02 / WH-04: positive observations, not authoritative read state.
-- No message identifier/body, buyer identifier, token or platform write receipt.
CREATE TABLE IF NOT EXISTS app.meli_after_sales_unread_hints (
    store_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    parent_seller_id text NOT NULL CHECK (parent_seller_id ~ '^[1-9][0-9]{0,29}$'),
    site_id text NOT NULL CHECK (site_id ~ '^[A-Z]{3}$' AND site_id <> 'CBT'),
    seller_id text NOT NULL CHECK (seller_id ~ '^[1-9][0-9]{0,29}$'),
    pack_id text NOT NULL CHECK (pack_id ~ '^[1-9][0-9]{0,29}$'),
    unread_count integer NOT NULL CHECK (unread_count BETWEEN 1 AND 1000000),
    observed_at timestamptz NOT NULL,
    -- Local viewing acknowledgement only; never a platform read receipt.
    handled_at timestamptz,
    PRIMARY KEY (store_id,site_id,seller_id,pack_id),
    FOREIGN KEY (store_id,owner_user_id)
        REFERENCES app.meli_store_connections(id,owner_user_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS meli_after_sales_unread_hints_owner_observed_idx
    ON app.meli_after_sales_unread_hints(owner_user_id,observed_at DESC);
ALTER TABLE app.meli_after_sales_unread_hints ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.meli_after_sales_unread_hints FROM PUBLIC;
