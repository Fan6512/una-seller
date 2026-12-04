-- WB-02: product-library date filters and stable ordering use the immutable creation timestamp.
-- created_at already exists and is NOT NULL; this migration adds only the matching owner-scoped index.
CREATE INDEX IF NOT EXISTS own_products_owner_created_idx
    ON app.own_products (owner_user_id, created_at DESC, id DESC);
