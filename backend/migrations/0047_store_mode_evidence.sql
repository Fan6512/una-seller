-- AUTH-02 / STORE-MODE-01: independent operating-mode read evidence and durable retry lease.
-- This table does not authorize or update the publication route.
CREATE TABLE IF NOT EXISTS app.meli_store_mode_checks (
    store_id uuid PRIMARY KEY,
    owner_user_id uuid NOT NULL,
    scope_key text NOT NULL CHECK (scope_key ~ '^[0-9a-f]{64}$'),
    evidence_version integer NOT NULL CHECK (evidence_version > 0),
    state text NOT NULL CHECK (state IN ('verifying','verified','failed','paused')),
    attempt_count integer NOT NULL DEFAULT 1 CHECK (attempt_count BETWEEN 0 AND 5),
    lease_id uuid,
    lease_until timestamptz,
    retry_at timestamptz,
    checked_at timestamptz,
    sites jsonb,
    FOREIGN KEY (store_id, owner_user_id)
        REFERENCES app.meli_store_connections(id, owner_user_id) ON DELETE CASCADE,
    CHECK (
        (state='verifying' AND attempt_count BETWEEN 1 AND 5 AND lease_id IS NOT NULL AND lease_until IS NOT NULL
            AND retry_at IS NULL AND checked_at IS NULL AND sites IS NULL)
        OR (state='verified' AND attempt_count=0 AND lease_id IS NULL AND lease_until IS NULL
            AND retry_at IS NULL AND checked_at IS NOT NULL
            AND sites IS NOT NULL AND jsonb_typeof(sites)='array')
        OR (state='failed' AND attempt_count BETWEEN 1 AND 4 AND lease_id IS NULL AND lease_until IS NULL
            AND retry_at IS NOT NULL AND checked_at IS NULL AND sites IS NULL)
        OR (state='paused' AND attempt_count=5 AND lease_id IS NULL AND lease_until IS NULL
            AND retry_at IS NULL AND checked_at IS NULL AND sites IS NULL)
    )
);
ALTER TABLE app.meli_store_mode_checks ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.meli_store_mode_checks FROM PUBLIC;

-- One shared C0 admission lease, independent of either evidence record.
CREATE TABLE IF NOT EXISTS app.meli_cbt_read_leases (
    store_id uuid PRIMARY KEY,
    owner_user_id uuid NOT NULL,
    lease_id uuid NOT NULL,
    lease_until timestamptz NOT NULL,
    FOREIGN KEY (store_id, owner_user_id)
        REFERENCES app.meli_store_connections(id, owner_user_id) ON DELETE CASCADE
);
ALTER TABLE app.meli_cbt_read_leases ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.meli_cbt_read_leases FROM PUBLIC;
