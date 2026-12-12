-- Reserve before sending. A crash or ambiguous result blocks further writes
-- to the same conversation until independently reconciled. No customer text.
CREATE TABLE IF NOT EXISTS app.after_sales_replies (
    store_id uuid NOT NULL REFERENCES app.meli_store_connections(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    site_id text NOT NULL,
    seller_id text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('question','message','claim')),
    conversation_id text NOT NULL,
    revision text NOT NULL,
    state text NOT NULL DEFAULT 'unknown' CHECK (state IN ('unknown','accepted','rejected')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(store_id,site_id,seller_id,kind,conversation_id,revision)
);
CREATE UNIQUE INDEX IF NOT EXISTS after_sales_one_pending_reply
    ON app.after_sales_replies(store_id,site_id,seller_id,kind,conversation_id)
    WHERE state='unknown';
ALTER TABLE app.after_sales_replies ENABLE ROW LEVEL SECURITY;

-- Each explicit retry names the last confirmed rejection it is resolving.
ALTER TABLE app.after_sales_replies ADD COLUMN IF NOT EXISTS attempt bigint NOT NULL DEFAULT 1;
ALTER TABLE app.after_sales_replies ADD COLUMN IF NOT EXISTS retry_at timestamptz;

-- Keep legacy outcomes locked. Old 4xx classifications lack no-write evidence.
BEGIN;
ALTER TABLE app.after_sales_replies
 ADD COLUMN IF NOT EXISTS content_hash bytea,
 ADD COLUMN IF NOT EXISTS source_hash bytea,
 ADD COLUMN IF NOT EXISTS check_reason text,
 ADD COLUMN IF NOT EXISTS checks integer NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS manual_checks integer NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS last_manual_check_at timestamptz,
 ADD COLUMN IF NOT EXISTS last_manual_check_state text;
DO $after_sales$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.after_sales_replies'::regclass AND conname='after_sales_replies_state_check'
        AND pg_get_constraintdef(oid) LIKE '%reserved%' AND pg_get_constraintdef(oid) LIKE '%verifying%') THEN
        ALTER TABLE app.after_sales_replies DROP CONSTRAINT IF EXISTS after_sales_replies_state_check;
        ALTER TABLE app.after_sales_replies ADD CONSTRAINT after_sales_replies_state_check
            CHECK (state IN ('reserved','verifying','unknown','accepted','rejected'));
    END IF;
END $after_sales$;
UPDATE app.after_sales_replies SET state='unknown',retry_at=NULL
 WHERE state='rejected' AND content_hash IS NULL AND kind='question';
CREATE UNIQUE INDEX IF NOT EXISTS after_sales_pending_v2
 ON app.after_sales_replies(store_id,site_id,seller_id,kind,conversation_id)
 WHERE state IN ('reserved','verifying','unknown');
COMMIT;
