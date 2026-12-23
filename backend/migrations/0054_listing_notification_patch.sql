-- Verified incremental fields; historical notification rows have no patch evidence.
ALTER TABLE app.meli_item_notifications ADD COLUMN IF NOT EXISTS listing_patch jsonb;
