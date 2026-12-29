BEGIN;
ALTER TABLE app.cbt_publication_attempts
 ADD COLUMN IF NOT EXISTS verify_after timestamptz,
 ADD COLUMN IF NOT EXISTS checked_at timestamptz,
 ADD COLUMN IF NOT EXISTS verify_count integer NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS verification text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS cbt_publication_verify_due ON app.cbt_publication_attempts
 (COALESCE(verify_after,active_request_deadline)) WHERE released_at IS NULL AND state IN ('pending_verify','submitting') AND site_errors='{}'::jsonb;
ALTER TABLE app.cbt_publication_skips ADD COLUMN IF NOT EXISTS batch_id uuid;
COMMIT;
