-- WB-02: product-library date filters and stable ordering use the immutable creation timestamp.
-- created_at already exists and is NOT NULL; this migration adds only the matching owner-scoped index.
-- Retain own_products_owner_recent_idx for rollback to the previous ordering.
-- Ordinary CREATE INDEX blocks writes while building; apply in the migration window.
CREATE INDEX IF NOT EXISTS own_products_owner_created_idx
    ON app.own_products (owner_user_id, created_at DESC, id DESC);
