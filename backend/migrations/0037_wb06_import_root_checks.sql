-- WB-06 durable reconciliation queue. A row is scheduling state, NOT proof
-- that an old root cannot migrate. Never grant import based on state alone.
CREATE TABLE IF NOT EXISTS app.meli_import_root_checks (
    owner_user_id uuid NOT NULL,
    merchant_id text NOT NULL,
    identity_kind text NOT NULL DEFAULT 'legacy' CHECK (identity_kind='legacy'),
    root_item_id text NOT NULL,
    queue_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','checking','not_started','migrated','conflict')),
    family_id text CHECK (family_id ~ '^[0-9]{1,30}$'),
    evidence jsonb CHECK (evidence IS NULL OR jsonb_typeof(evidence)='object'),
    observed_at timestamptz,
    next_check_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    lease_until timestamptz,
    lease_generation bigint NOT NULL DEFAULT 0 CHECK (lease_generation >= 0),
    attempts bigint NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error text NOT NULL DEFAULT '' CHECK (length(last_error)<=512),
    PRIMARY KEY (owner_user_id, merchant_id, root_item_id),
    FOREIGN KEY (owner_user_id, merchant_id, identity_kind, root_item_id)
        REFERENCES app.meli_import_identities(owner_user_id, merchant_id, identity_kind, identity_value)
        ON DELETE CASCADE,
    CHECK ((state='checking') = (lease_until IS NOT NULL)),
    CHECK (state NOT IN ('not_started','migrated','conflict') OR (observed_at IS NOT NULL AND evidence IS NOT NULL)),
    CHECK (state<>'migrated' OR family_id IS NOT NULL)
);
-- Support re-Apply on isolated databases created by the first Draft slice.
ALTER TABLE app.meli_import_root_checks ADD COLUMN IF NOT EXISTS queue_id uuid NOT NULL DEFAULT gen_random_uuid();
-- A checkpoint is a private bounded read transcript, never a commit token.
ALTER TABLE app.meli_import_root_checks ADD COLUMN IF NOT EXISTS read_checkpoint jsonb;
ALTER TABLE app.meli_import_root_checks ADD COLUMN IF NOT EXISTS checkpoint_at timestamptz;
CREATE INDEX IF NOT EXISTS meli_import_root_checks_checkpoint_at_idx
    ON app.meli_import_root_checks(checkpoint_at) WHERE checkpoint_at IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS meli_import_root_checks_queue_id_key
    ON app.meli_import_root_checks(queue_id);
CREATE INDEX IF NOT EXISTS meli_import_root_checks_global_due_idx
    ON app.meli_import_root_checks(next_check_at, owner_user_id, merchant_id, root_item_id)
    WHERE state IN ('pending','not_started');
CREATE INDEX IF NOT EXISTS meli_import_root_checks_global_lease_idx
    ON app.meli_import_root_checks(lease_until, owner_user_id, merchant_id, root_item_id)
    WHERE state='checking';
CREATE INDEX IF NOT EXISTS meli_import_root_checks_due_idx
    ON app.meli_import_root_checks(owner_user_id, merchant_id, next_check_at, root_item_id)
    WHERE state IN ('pending','not_started');
CREATE INDEX IF NOT EXISTS meli_import_root_checks_lease_idx
    ON app.meli_import_root_checks(owner_user_id, merchant_id, lease_until)
    WHERE state='checking';
CREATE INDEX IF NOT EXISTS meli_import_root_checks_family_idx
    ON app.meli_import_root_checks(owner_user_id, merchant_id, family_id)
    WHERE family_id IS NOT NULL;
ALTER TABLE app.meli_import_root_checks ENABLE ROW LEVEL SECURITY;

-- Idempotent: don't reset previously observed, claimed or deferred rows.
INSERT INTO app.meli_import_root_checks(owner_user_id, merchant_id, root_item_id)
SELECT l.owner_user_id, l.merchant_id, l.identity_value
FROM app.meli_import_identities l
WHERE l.identity_kind='legacy'
AND NOT EXISTS (
    SELECT 1 FROM app.meli_import_identities f
    WHERE f.owner_user_id=l.owner_user_id AND f.merchant_id=l.merchant_id
    AND f.own_product_id=l.own_product_id AND f.identity_kind='family'
)
ON CONFLICT DO NOTHING;
