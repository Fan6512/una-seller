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
