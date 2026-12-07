-- PUB-06A: track the age of the upstream scroll cursor independently
-- from task activity (leases, retries, detail saves and status transitions).
--
-- Existing non-empty cursors intentionally remain NULL: their checkpoint time
-- cannot be reconstructed safely, so claimListingTask treats them as stale and
-- restarts discovery while preserving staged unique IDs and saved details.
ALTER TABLE app.meli_listing_tasks
    ADD COLUMN IF NOT EXISTS scroll_id_updated_at timestamptz;

-- An empty cursor has no lifetime. Keep its timestamp empty on re-application.
UPDATE app.meli_listing_tasks
SET scroll_id_updated_at = NULL
WHERE scroll_id = ''
  AND scroll_id_updated_at IS NOT NULL;

-- Separate the expiry restart budget from manual, incomplete and shutdown resets.
ALTER TABLE app.meli_listing_tasks
    ADD COLUMN IF NOT EXISTS cursor_expiry_restarts integer NOT NULL DEFAULT 0 CHECK (cursor_expiry_restarts >= 0);
