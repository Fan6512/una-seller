-- User-owned display alias for a Mercado Libre store connection.
-- Keep the official Mercado Libre nickname intact and allow this migration
-- to run repeatedly during application startup.
ALTER TABLE app.meli_store_connections
    ADD COLUMN IF NOT EXISTS display_name text;

-- Keep direct SQL writes and future services within the same Unicode code-point
-- limit enforced by the application service. This migration is replay-safe.
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_store_connections'::regclass
          AND conname='meli_store_connections_display_name_length_check') THEN
        ALTER TABLE app.meli_store_connections
            ADD CONSTRAINT meli_store_connections_display_name_length_check
            CHECK (display_name IS NULL OR char_length(display_name) <= 32);
    END IF;
END;
$migration$;
