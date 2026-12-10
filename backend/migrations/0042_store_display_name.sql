-- User-owned display alias for a Mercado Libre store connection.
-- Keep the official Mercado Libre nickname intact and allow this migration
-- to run repeatedly during application startup.
ALTER TABLE app.meli_store_connections
    ADD COLUMN IF NOT EXISTS display_name text;
