-- AUTH-02 / STORE-MODE-01: independent operating-mode read evidence and durable retry lease.
-- This table does not authorize or update the publication route.
CREATE TABLE IF NOT EXISTS app.meli_store_mode_checks (
    store_id uuid PRIMARY KEY,
    owner_user_id uuid NOT NULL,
    scope_key text NOT NULL CHECK (scope_key ~ '^[0-9a-f]{64}$'),
    evidence_version integer NOT NULL CHECK (evidence_version > 0),
    state text NOT NULL CHECK (state IN ('verifying','verified','failed')),
    lease_id uuid,
    lease_until timestamptz,
    retry_at timestamptz,
    checked_at timestamptz,
    sites jsonb,
    FOREIGN KEY (store_id, owner_user_id)
        REFERENCES app.meli_store_connections(id, owner_user_id) ON DELETE CASCADE,
    CHECK (
        (state='verifying' AND lease_id IS NOT NULL AND lease_until IS NOT NULL
            AND retry_at IS NULL AND checked_at IS NULL AND sites IS NULL)
        OR (state='verified' AND lease_id IS NULL AND lease_until IS NULL
            AND retry_at IS NULL AND checked_at IS NOT NULL
            AND sites IS NOT NULL AND jsonb_typeof(sites)='array')
        OR (state='failed' AND lease_id IS NULL AND lease_until IS NULL
            AND retry_at IS NOT NULL AND checked_at IS NULL AND sites IS NULL)
    )
);
ALTER TABLE app.meli_store_mode_checks ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.meli_store_mode_checks FROM PUBLIC;
