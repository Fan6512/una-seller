-- Private, durable one-item backfill work. It is deliberately separate from
-- the whole-scope listing scan, which owns scan progress and synced_at.
CREATE TABLE IF NOT EXISTS app.meli_order_listing_backfills (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    store_id uuid NOT NULL,
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    parent_seller_id text NOT NULL CHECK (parent_seller_id ~ '^[1-9][0-9]{0,29}$'),
    site_id text NOT NULL CHECK (site_id ~ '^[A-Z]{3}$' AND site_id <> 'CBT'),
    logistic_type text NOT NULL,
    seller_id text NOT NULL CHECK (seller_id ~ '^[1-9][0-9]{0,29}$'),
    listing_id text NOT NULL CHECK (listing_id ~ '^[A-Z]{3}[0-9]{1,30}$' AND left(listing_id,3)=site_id),
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','retry_wait','completed','failed')),
    failures integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
    error_code text NOT NULL DEFAULT '',
    next_due_at timestamptz NOT NULL DEFAULT now(),
    lease_token uuid,
    lease_until timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    FOREIGN KEY (store_id,owner_user_id) REFERENCES app.meli_store_connections(id,owner_user_id) ON DELETE CASCADE,
    UNIQUE (store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id,listing_id),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL)),
    CHECK ((state='running') = (lease_token IS NOT NULL)),
    CHECK ((state IN ('completed','failed')) = (finished_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS meli_order_listing_backfills_due_idx
    ON app.meli_order_listing_backfills(next_due_at,id)
    WHERE state IN ('queued','retry_wait','running');
ALTER TABLE app.meli_order_listing_backfills ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.meli_order_listing_backfills FROM PUBLIC;
