-- Durable, owner-scoped claim action receipts. Never replay a platform POST
-- after an ambiguous outcome; the only recovery path is read-only reconciliation.
CREATE UNIQUE INDEX IF NOT EXISTS meli_store_connections_claim_owner_key
    ON app.meli_store_connections(id,owner_user_id);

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
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    dispatched boolean NOT NULL DEFAULT false,
    dispatched_at timestamptz,
    post_returned_at timestamptz,
    post_response_ok boolean NOT NULL DEFAULT false,
    CHECK (dispatched = (dispatched_at IS NOT NULL)),
    CHECK (post_returned_at IS NULL OR (dispatched_at IS NOT NULL AND post_returned_at >= dispatched_at)),
    CHECK (NOT post_response_ok OR post_returned_at IS NOT NULL),
    baseline jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(baseline)='object'),
    action_history_seen boolean NOT NULL DEFAULT false,
    check_reason text NOT NULL DEFAULT '',
    last_checked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT meli_claim_actions_store_owner
        FOREIGN KEY (store_id,owner_user_id) REFERENCES app.meli_store_connections(id,owner_user_id) ON DELETE CASCADE,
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
    ON app.meli_claim_actions(site_id,seller_id,claim_id)
    WHERE state IN ('reserved','verifying','unknown','submitted');

CREATE INDEX IF NOT EXISTS meli_claim_actions_owner_recent
    ON app.meli_claim_actions(owner_user_id,store_id,site_id,seller_id,claim_id,created_at DESC);

ALTER TABLE app.meli_claim_actions ENABLE ROW LEVEL SECURITY;

COMMENT ON TABLE app.meli_claim_actions IS
    'Server-only claim action idempotency and readback receipts; never stores customer message text or raw platform payloads.';

-- Database protection complements application CAS and protects immutable evidence.
CREATE OR REPLACE FUNCTION app.guard_meli_claim_action_update() RETURNS trigger
LANGUAGE plpgsql AS $cs05$
BEGIN
    IF OLD.state IN ('accepted','rejected') OR NEW.revision <> OLD.revision + 1
       OR (OLD.dispatched AND NOT NEW.dispatched)
       OR (NOT OLD.dispatched AND NEW.dispatched AND (OLD.state <> 'reserved' OR NEW.state <> 'verifying' OR NEW.post_returned_at IS NOT NULL))
       OR (OLD.post_returned_at IS NULL AND NEW.post_returned_at IS NOT NULL AND (NOT OLD.dispatched OR OLD.state <> 'verifying' OR NEW.state <> 'verifying'))
       OR (OLD.dispatched_at IS NOT NULL AND NEW.dispatched_at IS DISTINCT FROM OLD.dispatched_at)
       OR (OLD.post_returned_at IS NOT NULL AND (NEW.post_returned_at IS DISTINCT FROM OLD.post_returned_at OR NEW.post_response_ok IS DISTINCT FROM OLD.post_response_ok))
       OR (NEW.state IN ('accepted','rejected') AND NEW.dispatched AND NEW.post_returned_at IS NULL)
       OR ROW(NEW.id,NEW.store_id,NEW.owner_user_id,NEW.site_id,NEW.seller_id,NEW.claim_id,
              NEW.request_id,NEW.action_type,NEW.percentage,NEW.amount,NEW.currency_id,NEW.baseline,NEW.created_at)
          IS DISTINCT FROM
          ROW(OLD.id,OLD.store_id,OLD.owner_user_id,OLD.site_id,OLD.seller_id,OLD.claim_id,
              OLD.request_id,OLD.action_type,OLD.percentage,OLD.amount,OLD.currency_id,OLD.baseline,OLD.created_at) THEN
        RAISE EXCEPTION 'invalid claim action transition' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$cs05$;
DROP TRIGGER IF EXISTS meli_claim_action_update_guard ON app.meli_claim_actions;
CREATE TRIGGER meli_claim_action_update_guard BEFORE UPDATE ON app.meli_claim_actions
FOR EACH ROW EXECUTE FUNCTION app.guard_meli_claim_action_update();

-- Recovery seals an unreceived request without manufacturing a refund receipt.
-- Reservation and seal serialize on the same owner-scoped claim row.
CREATE TABLE IF NOT EXISTS app.meli_claim_action_seals (
    store_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    site_id text NOT NULL CHECK (site_id ~ '^[A-Z]{3,8}$'),
    seller_id text NOT NULL CHECK (seller_id ~ '^[0-9]{1,30}$'),
    claim_id text NOT NULL CHECK (claim_id ~ '^[0-9]{1,30}$'),
    request_id uuid NOT NULL,
    sealed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(store_id,site_id,seller_id,claim_id,request_id),
    FOREIGN KEY(store_id,owner_user_id) REFERENCES app.meli_store_connections(id,owner_user_id) ON DELETE CASCADE
);
ALTER TABLE app.meli_claim_action_seals ENABLE ROW LEVEL SECURITY;
COMMENT ON TABLE app.meli_claim_action_seals IS 'Durable do-not-dispatch request IDs; no platform writes or raw payloads.';
