-- AUTH-02 per-store operational preferences; defaults preserve existing behavior.
-- Do not reuse OAuth status or visibility preferences as execution policy.
ALTER TABLE app.meli_store_connections
    ADD COLUMN IF NOT EXISTS operations_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN IF NOT EXISTS messages_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN IF NOT EXISTS read_only_protection boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS publication_enabled boolean NOT NULL DEFAULT true;
