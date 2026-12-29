BEGIN;
ALTER TABLE app.meli_listing_tasks ADD COLUMN IF NOT EXISTS incremental boolean NOT NULL DEFAULT false;
ALTER TABLE app.meli_published_listings ADD COLUMN IF NOT EXISTS checked_at timestamptz;
ALTER TABLE app.meli_order_listing_backfills ADD COLUMN IF NOT EXISTS refresh_after timestamptz;
CREATE INDEX IF NOT EXISTS meli_listing_reconcile_due ON app.meli_listing_tasks(finished_at) WHERE state='completed';
COMMIT;
