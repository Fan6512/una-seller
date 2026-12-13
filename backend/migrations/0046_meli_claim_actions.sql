-- Durable, owner-scoped claim action receipts. Never replay a platform POST
-- after an ambiguous outcome; the only recovery path is read-only reconciliation.
CREATE TABLE IF NOT EXISTS app.meli_claim_actions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    store_id uuid NOT NULL REFERENCES app.meli_store_connections(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    site_id text NOT NULL CHECK (site_id ~ '^[A-Z]{3,8}$'),
    seller_id text NOT NULL CHECK (seller_id ~ '^[0-9]{1,30}$'),
    claim_id text NOT NULL CHECK (claim_id ~ '^[0-9]{1,30}$'),
    request_id uuid NOT NULL,
    action_type text NOT NULL CHECK (action_type IN ('open_dispute','partial_refund','refund')),
    state text NOT NULL DEFAULT 'reserved'
        CHECK (state IN ('reserved','verifying','unknown','submitted','accepted','rejected')),
    percentage numeric(12,8),
    amount numeric(20,8),
    currency_id text NOT NULL DEFAULT '',
    claim_status text NOT NULL DEFAULT '',
    claim_stage text NOT NULL DEFAULT '',
    resolution_reason text NOT NULL DEFAULT '',
    expected_resolution text NOT NULL DEFAULT '',
    expected_resolution_status text NOT NULL DEFAULT '',
    source_last_updated timestamptz,
    action_history_seen boolean NOT NULL DEFAULT false,
    check_reason text NOT NULL DEFAULT '',
    last_checked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT meli_claim_actions_request_unique
        UNIQUE (store_id,site_id,seller_id,claim_id,request_id),
    CONSTRAINT meli_claim_actions_amount_shape CHECK (
        (action_type='partial_refund' AND percentage IS NOT NULL AND percentage > 0 AND percentage < 100
            AND amount IS NOT NULL AND amount > 0 AND currency_id ~ '^[A-Z]{3,8}$')
        OR
        (action_type<>'partial_refund' AND percentage IS NULL AND amount IS NULL AND currency_id='')
    )
);

-- One unresolved decision per claim. A terminal accepted/rejected action can
-- be followed by a fresh, separately confirmed operation when platform actions allow it.
CREATE UNIQUE INDEX IF NOT EXISTS meli_claim_actions_one_active
    ON app.meli_claim_actions(store_id,site_id,seller_id,claim_id)
    WHERE state IN ('reserved','verifying','unknown','submitted');

CREATE INDEX IF NOT EXISTS meli_claim_actions_owner_recent
    ON app.meli_claim_actions(owner_user_id,store_id,site_id,seller_id,claim_id,created_at DESC);

ALTER TABLE app.meli_claim_actions ENABLE ROW LEVEL SECURITY;

COMMENT ON TABLE app.meli_claim_actions IS
    'Server-only claim action idempotency and readback receipts; never stores customer message text or raw platform payloads.';
