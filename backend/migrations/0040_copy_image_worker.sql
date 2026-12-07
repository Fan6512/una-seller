-- WB-06C necessary originals: reuse media_refs as the durable work queue.
-- Existing ready assets and historical migrations remain unchanged.
ALTER TABLE app.media_refs
    ADD COLUMN IF NOT EXISTS copy_attempts integer NOT NULL DEFAULT 0 CHECK (copy_attempts >= 0 AND copy_attempts <= 3),
    ADD COLUMN IF NOT EXISTS copy_next_due_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    ADD COLUMN IF NOT EXISTS copy_lease_token uuid,
    ADD COLUMN IF NOT EXISTS copy_lease_until timestamptz,
    ADD COLUMN IF NOT EXISTS copy_error_code text NOT NULL DEFAULT '' CHECK (length(copy_error_code)<=80);

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app.media_refs'::regclass AND conname='media_refs_copy_lease_check') THEN
        ALTER TABLE app.media_refs ADD CONSTRAINT media_refs_copy_lease_check CHECK (
            (copy_lease_token IS NULL) = (copy_lease_until IS NULL)
            AND (state='pending' OR copy_lease_token IS NULL));
    END IF;
END;
$$;
CREATE INDEX IF NOT EXISTS media_refs_copy_due_idx
    ON app.media_refs(copy_next_due_at,created_at,own_product_id,variant_key,position)
    WHERE state='pending';
