-- WB-06D-3.4B: durable batch schema and commit-time integrity.
-- 0042 is owned by the independent store-display-name change; this migration
-- intentionally uses 0043 and is replay-safe because migrations.Apply runs all
-- registered SQL on every explicit migration invocation.

CREATE OR REPLACE FUNCTION app.meli_copy_validate_sealed_partitions(p_value jsonb)
RETURNS boolean
LANGUAGE plpgsql
IMMUTABLE
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_partition jsonb;
    v_ordinal_json jsonb;
    v_merchant text;
    v_digest text;
    v_state text;
    v_reason text;
    v_blocked_at text;
    v_ordinal_text text;
    v_ordinal integer;
    v_previous integer;
    v_merchants text[] := ARRAY[]::text[];
    v_ordinals integer[] := ARRAY[]::integer[];
    v_total_ordinals integer := 0;
BEGIN
    IF jsonb_typeof(p_value) <> 'object'
       OR p_value->>'version' <> '1'
       OR jsonb_typeof(p_value->'partitions') <> 'array' THEN
        RETURN false;
    END IF;
    IF (p_value - ARRAY['version','partitions']) <> '{}'::jsonb
       OR jsonb_array_length(p_value->'partitions') > 100 THEN
        RETURN false;
    END IF;

    FOR v_partition IN
        SELECT value FROM jsonb_array_elements(p_value->'partitions')
    LOOP
        IF jsonb_typeof(v_partition) <> 'object'
           OR (v_partition - ARRAY['merchant_id','ordinals','partition_digest','authorization_state','blocked_reason','blocked_at']) <> '{}'::jsonb
           OR jsonb_typeof(v_partition->'ordinals') <> 'array' THEN
            RETURN false;
        END IF;

        v_merchant := v_partition->>'merchant_id';
        v_digest := v_partition->>'partition_digest';
        v_state := v_partition->>'authorization_state';
        v_reason := v_partition->>'blocked_reason';
        v_blocked_at := v_partition->>'blocked_at';

        IF v_merchant IS NULL OR v_merchant !~ '^[0-9]{1,30}$'
           OR v_merchant = ANY(v_merchants)
           OR v_digest IS NULL OR v_digest !~ '^[0-9a-f]{64}$'
           OR v_state IS NULL OR v_state NOT IN ('active','blocked') THEN
            RETURN false;
        END IF;
        v_merchants := array_append(v_merchants, v_merchant);

        IF jsonb_array_length(v_partition->'ordinals') < 1
           OR jsonb_array_length(v_partition->'ordinals') > 100 THEN
            RETURN false;
        END IF;

        IF v_state = 'active' THEN
            IF v_reason IS NOT NULL OR v_blocked_at IS NOT NULL THEN
                RETURN false;
            END IF;
        ELSE
            IF v_reason IS NULL OR v_reason NOT IN ('authorization_changed','identity_conflict')
               OR v_blocked_at IS NULL THEN
                RETURN false;
            END IF;
            BEGIN
                PERFORM v_blocked_at::timestamptz;
            EXCEPTION WHEN others THEN
                RETURN false;
            END;
        END IF;

        v_previous := 0;
        FOR v_ordinal_json IN
            SELECT value FROM jsonb_array_elements(v_partition->'ordinals')
        LOOP
            IF jsonb_typeof(v_ordinal_json) <> 'number' THEN
                RETURN false;
            END IF;
            v_ordinal_text := v_ordinal_json #>> '{}';
            IF v_ordinal_text !~ '^[1-9][0-9]*$' THEN
                RETURN false;
            END IF;
            v_ordinal := v_ordinal_text::integer;
            IF v_ordinal <= v_previous OR v_ordinal = ANY(v_ordinals) THEN
                RETURN false;
            END IF;
            v_previous := v_ordinal;
            v_ordinals := array_append(v_ordinals, v_ordinal);
            v_total_ordinals := v_total_ordinals + 1;
            IF v_total_ordinals > 100 THEN
                RETURN false;
            END IF;
        END LOOP;
    END LOOP;
    RETURN true;
EXCEPTION WHEN others THEN
    RETURN false;
END;
$$;

CREATE TABLE IF NOT EXISTS app.meli_copy_batches (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
    request_id uuid NOT NULL,
    payload_digest text NOT NULL CHECK (payload_digest ~ '^[0-9a-f]{64}$'),
    state text NOT NULL DEFAULT 'resolving'
        CHECK (state IN ('resolving','copying','completed','partial','needs_review','cancelled')),
    plan_revision integer NOT NULL DEFAULT 1 CHECK (plan_revision = 1),
    sealed_merchant_partitions jsonb NOT NULL
        DEFAULT '{"version":1,"partitions":[]}'::jsonb
        CHECK (app.meli_copy_validate_sealed_partitions(sealed_merchant_partitions)),
    provider_get_attempts_reserved integer NOT NULL DEFAULT 0
        CHECK (provider_get_attempts_reserved BETWEEN 0 AND 4096),
    identity_evidence_bytes integer NOT NULL DEFAULT 0
        CHECK (identity_evidence_bytes BETWEEN 0 AND 16777216),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz,
    cancelled_at timestamptz,
    UNIQUE(owner_user_id, request_id),
    UNIQUE(owner_user_id, id),
    UNIQUE(owner_user_id, id, plan_revision),
    CHECK ((state IN ('completed','partial','needs_review','cancelled')) = (finished_at IS NOT NULL)),
    CHECK (state <> 'completed' OR cancelled_at IS NULL)
);

CREATE TABLE IF NOT EXISTS app.meli_copy_batch_groups (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id uuid NOT NULL,
    batch_id uuid NOT NULL,
    merchant_id text NOT NULL CHECK (merchant_id ~ '^[0-9]{1,30}$'),
    identity_model text NOT NULL CHECK (identity_model IN ('legacy','up')),
    identity_key text NOT NULL,
    representative_ordinal integer NOT NULL CHECK (representative_ordinal BETWEEN 1 AND 100),
    plan_revision integer NOT NULL CHECK (plan_revision = 1),
    evidence_digest text CHECK (evidence_digest IS NULL OR evidence_digest ~ '^[0-9a-f]{64}$'),
    planning_evidence_version integer,
    planning_identity_evidence jsonb,
    state text NOT NULL CHECK (state IN ('released','blocked','needs_review','completed','cancelled')),
    reason_code text NOT NULL DEFAULT '' CHECK (length(reason_code) <= 80),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz,
    UNIQUE(owner_user_id, batch_id, id),
    UNIQUE(batch_id, merchant_id, identity_model, identity_key),
    FOREIGN KEY(owner_user_id, batch_id, plan_revision)
        REFERENCES app.meli_copy_batches(owner_user_id, id, plan_revision) ON DELETE CASCADE,
    CHECK (
        (identity_model='legacy' AND identity_key ~ '^CBT[0-9]{1,30}$')
        OR (identity_model='up' AND identity_key ~ '^[0-9]{1,30}$')
    ),
    CHECK (
        (planning_evidence_version IS NULL AND planning_identity_evidence IS NULL)
        OR (planning_evidence_version IS NOT NULL AND planning_evidence_version > 0
            AND planning_identity_evidence IS NOT NULL AND jsonb_typeof(planning_identity_evidence)='object')
    ),
    CHECK (
        (state='released' AND finished_at IS NULL
            AND evidence_digest IS NOT NULL
            AND planning_evidence_version IS NOT NULL
            AND planning_identity_evidence IS NOT NULL)
        OR
        (state<>'released' AND finished_at IS NOT NULL)
    ),
    CHECK (state <> 'completed' OR
        (evidence_digest IS NOT NULL AND planning_evidence_version IS NULL AND planning_identity_evidence IS NULL))
);

CREATE TABLE IF NOT EXISTS app.meli_copy_batch_selections (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id uuid NOT NULL,
    batch_id uuid NOT NULL,
    ordinal integer NOT NULL CHECK (ordinal BETWEEN 1 AND 100),
    store_id uuid NOT NULL,
    site_id text NOT NULL CHECK (site_id ~ '^[A-Z]{3}$' AND site_id <> 'CBT'),
    logistic_type text NOT NULL CHECK (length(logistic_type) BETWEEN 1 AND 64 AND logistic_type=btrim(logistic_type)),
    item_id text NOT NULL CHECK (item_id ~ '^[A-Z]{3}[0-9]{1,30}$' AND left(item_id,3)=site_id),
    state text NOT NULL DEFAULT 'pending_identity'
        CHECK (state IN ('pending_identity','resolved','unresolved','rejected','needs_review','grouped','cancelled')),
    merchant_id text CHECK (merchant_id IS NULL OR merchant_id ~ '^[0-9]{1,30}$'),
    identity_model text,
    identity_key text,
    evidence_digest text CHECK (evidence_digest IS NULL OR evidence_digest ~ '^[0-9a-f]{64}$'),
    evidence_version integer,
    identity_evidence jsonb,
    family_proof_digest text CHECK (family_proof_digest IS NULL OR family_proof_digest ~ '^[0-9a-f]{64}$'),
    access_hash text CHECK (access_hash IS NULL OR access_hash ~ '^[0-9a-f]{64}$'),
    markets_hash text CHECK (markets_hash IS NULL OR markets_hash ~ '^[0-9a-f]{64}$'),
    observed_at timestamptz,
    group_id uuid,
    reason_code text NOT NULL DEFAULT '' CHECK (length(reason_code) <= 80),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(batch_id, store_id, site_id, logistic_type, item_id),
    UNIQUE(batch_id, ordinal),
    UNIQUE(owner_user_id, batch_id, ordinal),
    FOREIGN KEY(owner_user_id, batch_id)
        REFERENCES app.meli_copy_batches(owner_user_id, id) ON DELETE CASCADE,
    FOREIGN KEY(owner_user_id, batch_id, group_id)
        REFERENCES app.meli_copy_batch_groups(owner_user_id, batch_id, id)
        DEFERRABLE INITIALLY DEFERRED,
    CHECK (
        (identity_model IS NULL AND identity_key IS NULL)
        OR (identity_model='legacy' AND identity_key IS NOT NULL AND identity_key ~ '^CBT[0-9]{1,30}
    ),
    CHECK (
        (evidence_version IS NULL AND identity_evidence IS NULL AND evidence_digest IS NULL)
        OR (evidence_version IS NOT NULL AND evidence_version > 0
            AND identity_evidence IS NOT NULL AND jsonb_typeof(identity_evidence)='object'
            AND evidence_digest IS NOT NULL)
    ),
    CHECK (state <> 'grouped' OR group_id IS NOT NULL),
    CHECK (group_id IS NULL OR
        (state IN ('grouped','needs_review','cancelled')
            AND merchant_id IS NOT NULL AND identity_model IS NOT NULL AND identity_key IS NOT NULL))
);

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_batch_groups'::regclass
          AND conname='meli_copy_batch_groups_representative_fk') THEN
        ALTER TABLE app.meli_copy_batch_groups
            ADD CONSTRAINT meli_copy_batch_groups_representative_fk
            FOREIGN KEY(owner_user_id, batch_id, representative_ordinal)
            REFERENCES app.meli_copy_batch_selections(owner_user_id, batch_id, ordinal)
            DEFERRABLE INITIALLY DEFERRED;
    END IF;
END;
$$;

CREATE TABLE IF NOT EXISTS app.meli_copy_batch_group_evidence (
    owner_user_id uuid NOT NULL,
    batch_id uuid NOT NULL,
    group_id uuid NOT NULL,
    evidence_version integer NOT NULL CHECK (evidence_version > 0),
    identity_evidence jsonb NOT NULL CHECK (jsonb_typeof(identity_evidence)='object'),
    evidence_digest text NOT NULL CHECK (evidence_digest ~ '^[0-9a-f]{64}$'),
    final_revalidation_digest text NOT NULL CHECK (final_revalidation_digest ~ '^[0-9a-f]{64}$'),
    candidate_digest text NOT NULL CHECK (candidate_digest ~ '^[0-9a-f]{64}$'),
    observed_at timestamptz NOT NULL,
    committed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(owner_user_id, batch_id, group_id),
    FOREIGN KEY(owner_user_id, batch_id, group_id)
        REFERENCES app.meli_copy_batch_groups(owner_user_id, batch_id, id) ON DELETE CASCADE
);

ALTER TABLE app.meli_copy_batches ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_copy_batch_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_copy_batch_selections ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_copy_batch_group_evidence ENABLE ROW LEVEL SECURITY;

CREATE INDEX IF NOT EXISTS meli_copy_batches_owner_created_idx
    ON app.meli_copy_batches(owner_user_id, created_at DESC, id);
CREATE INDEX IF NOT EXISTS meli_copy_batch_selections_batch_state_idx
    ON app.meli_copy_batch_selections(owner_user_id, batch_id, state, ordinal);
CREATE INDEX IF NOT EXISTS meli_copy_batch_groups_batch_state_idx
    ON app.meli_copy_batch_groups(owner_user_id, batch_id, state, id);

-- Add the task-kind columns without changing any existing single-copy row.
ALTER TABLE app.meli_copy_tasks
    ADD COLUMN IF NOT EXISTS task_kind text NOT NULL DEFAULT 'single_copy',
    ADD COLUMN IF NOT EXISTS batch_id uuid,
    ADD COLUMN IF NOT EXISTS batch_group_id uuid,
    ADD COLUMN IF NOT EXISTS provider_get_attempts_reserved integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS identity_recovery_state text,
    ADD COLUMN IF NOT EXISTS settlement_reason text;

-- Replace only the three 0039 checks whose frozen terminal matrix gains
-- batch_resolve/resolved. Identify old auto-named checks by their definitions,
-- not by conname or the removed pg_constraint.consrc field.
DO $$
DECLARE
    v_constraint record;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_state_v2_check') THEN
        FOR v_constraint IN
            SELECT conname, pg_get_constraintdef(oid) AS definition
            FROM pg_constraint
            WHERE conrelid='app.meli_copy_tasks'::regclass AND contype='c'
        LOOP
            IF v_constraint.definition LIKE '%queued%'
               AND v_constraint.definition LIKE '%retry_wait%'
               AND v_constraint.definition LIKE '%cancelled%'
               AND v_constraint.definition LIKE '%state%'
               AND v_constraint.definition NOT LIKE '%resolved%' THEN
                EXECUTE format('ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT %I', v_constraint.conname);
            END IF;
        END LOOP;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_state_v2_check
            CHECK (state IN ('queued','running','retry_wait','needs_review','completed','cancelled','resolved'))
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_state_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_state_v2_check;
    END IF;
END;
$$;

DO $$
DECLARE
    v_constraint record;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_finished_at_null_v2_check') THEN
        FOR v_constraint IN
            SELECT conname, pg_get_constraintdef(oid) AS definition
            FROM pg_constraint
            WHERE conrelid='app.meli_copy_tasks'::regclass AND contype='c'
        LOOP
            IF v_constraint.definition LIKE '%finished_at%'
               AND v_constraint.definition LIKE '%state%'
               AND v_constraint.definition NOT LIKE '%resolved%' THEN
                EXECUTE format('ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT %I', v_constraint.conname);
            END IF;
        END LOOP;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_finished_at_null_v2_check
            CHECK (state NOT IN ('completed','needs_review','cancelled','resolved') OR finished_at IS NOT NULL)
            NOT VALID;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_finished_at_active_v2_check
            CHECK (state IN ('completed','needs_review','cancelled','resolved') OR finished_at IS NULL)
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_finished_at_null_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_finished_at_null_v2_check;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_finished_at_active_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_finished_at_active_v2_check;
    END IF;
END;
$$;

DO $$
DECLARE
    v_constraint record;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_terminal_checkpoint_v2_check') THEN
        FOR v_constraint IN
            SELECT conname, pg_get_constraintdef(oid) AS definition
            FROM pg_constraint
            WHERE conrelid='app.meli_copy_tasks'::regclass AND contype='c'
        LOOP
            IF v_constraint.definition LIKE '%checkpoint%'
               AND v_constraint.definition LIKE '%state%'
               AND v_constraint.definition NOT LIKE '%resolved%' THEN
                EXECUTE format('ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT %I', v_constraint.conname);
            END IF;
        END LOOP;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_terminal_checkpoint_v2_check
            CHECK (state NOT IN ('completed','needs_review','cancelled','resolved') OR checkpoint IS NULL)
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_terminal_checkpoint_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_terminal_checkpoint_v2_check;
    END IF;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_owner_fk') THEN
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_batch_owner_fk
            FOREIGN KEY(owner_user_id, batch_id)
            REFERENCES app.meli_copy_batches(owner_user_id, id)
            ON DELETE CASCADE NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_owner_fk' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_batch_owner_fk;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_group_owner_fk') THEN
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_batch_group_owner_fk
            FOREIGN KEY(owner_user_id, batch_id, batch_group_id)
            REFERENCES app.meli_copy_batch_groups(owner_user_id, batch_id, id)
            ON DELETE CASCADE NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_group_owner_fk' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_batch_group_owner_fk;
    END IF;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_state_check') THEN
        ALTER TABLE app.meli_copy_tasks ADD CONSTRAINT meli_copy_tasks_kind_state_check CHECK (
            (task_kind='single_copy' AND state IN ('queued','running','retry_wait','needs_review','completed','cancelled'))
            OR (task_kind='batch_resolve' AND state IN ('queued','running','retry_wait','needs_review','resolved','cancelled'))
            OR (task_kind='batch_group_copy' AND state IN ('queued','running','retry_wait','needs_review','completed','cancelled'))
        ) NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_state_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_kind_state_check;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_association_check') THEN
        ALTER TABLE app.meli_copy_tasks ADD CONSTRAINT meli_copy_tasks_kind_association_check CHECK (
            (task_kind='single_copy'
                AND batch_id IS NULL AND batch_group_id IS NULL
                AND settlement_reason IS NULL AND identity_recovery_state IS NULL
                AND provider_get_attempts_reserved=0)
            OR
            (task_kind='batch_resolve'
                AND batch_id IS NOT NULL AND batch_group_id IS NULL
                AND request_id=batch_id AND product_id IS NULL
                AND identity_recovery_state IS NULL AND provider_get_attempts_reserved=0
                AND (settlement_reason IS NULL
                    OR (settlement_reason='retry_exhausted' AND state IN ('running','retry_wait'))))
            OR
            (task_kind='batch_group_copy'
                AND batch_id IS NOT NULL AND batch_group_id IS NOT NULL
                AND request_id=batch_group_id
                AND (settlement_reason IS NULL OR settlement_reason IN ('retry_exhausted','uptin_migration_deadline'))
                AND (settlement_reason IS NULL OR state IN ('running','retry_wait'))
                AND (identity_recovery_state IS NULL OR
                    (identity_recovery_state IN ('pending','block_required') AND state IN ('running','retry_wait')))
            )
        ) NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_association_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_kind_association_check;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_provider_get_attempts_check') THEN
        ALTER TABLE app.meli_copy_tasks ADD CONSTRAINT meli_copy_tasks_provider_get_attempts_check
            CHECK (provider_get_attempts_reserved BETWEEN 0 AND 4096
                AND (task_kind='batch_group_copy' OR provider_get_attempts_reserved=0))
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_provider_get_attempts_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_provider_get_attempts_check;
    END IF;
END;
$$;

CREATE UNIQUE INDEX IF NOT EXISTS meli_copy_tasks_one_coordinator_idx
    ON app.meli_copy_tasks(owner_user_id, batch_id)
    WHERE task_kind='batch_resolve' AND batch_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS meli_copy_tasks_one_group_child_idx
    ON app.meli_copy_tasks(batch_group_id)
    WHERE task_kind='batch_group_copy' AND batch_group_id IS NOT NULL;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_guard_update()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_old_parts jsonb;
    v_new_parts jsonb;
    v_old_part jsonb;
    v_new_part jsonb;
    v_old_count integer;
    v_new_count integer;
    v_index integer;
BEGIN
    IF TG_OP='DELETE' THEN
        IF EXISTS (SELECT 1 FROM app.users WHERE id=OLD.owner_user_id) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batches are retained until owner deletion';
        END IF;
        RETURN OLD;
    END IF;

    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id
       OR NEW.request_id IS DISTINCT FROM OLD.request_id
       OR NEW.payload_digest IS DISTINCT FROM OLD.payload_digest
       OR NEW.plan_revision IS DISTINCT FROM OLD.plan_revision
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch identity and plan are immutable';
    END IF;
    IF NEW.provider_get_attempts_reserved < OLD.provider_get_attempts_reserved
       OR NEW.identity_evidence_bytes < OLD.identity_evidence_bytes THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch counters are monotonic';
    END IF;
    IF OLD.cancelled_at IS NOT NULL AND NEW.cancelled_at IS DISTINCT FROM OLD.cancelled_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch cancellation time is immutable';
    END IF;
    IF OLD.finished_at IS NOT NULL AND NEW.finished_at IS DISTINCT FROM OLD.finished_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch finish time is immutable';
    END IF;
    IF OLD.state IN ('completed','partial','needs_review','cancelled') AND NEW.state IS DISTINCT FROM OLD.state THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='terminal copy batch state is immutable';
    END IF;
    IF OLD.state='copying' AND NEW.state='resolving' THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch state cannot regress';
    END IF;

    IF NEW.sealed_merchant_partitions IS DISTINCT FROM OLD.sealed_merchant_partitions THEN
        v_old_parts := OLD.sealed_merchant_partitions->'partitions';
        v_new_parts := NEW.sealed_merchant_partitions->'partitions';
        v_old_count := jsonb_array_length(v_old_parts);
        v_new_count := jsonb_array_length(v_new_parts);
        IF NEW.sealed_merchant_partitions->>'version' IS DISTINCT FROM OLD.sealed_merchant_partitions->>'version'
           OR v_new_count < v_old_count THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='sealed merchant partitions are append-only';
        END IF;
        IF v_old_count > 0 THEN
            FOR v_index IN 0..v_old_count-1 LOOP
                v_old_part := v_old_parts->v_index;
                v_new_part := v_new_parts->v_index;
                IF v_old_part->>'merchant_id' IS DISTINCT FROM v_new_part->>'merchant_id'
                   OR v_old_part->'ordinals' IS DISTINCT FROM v_new_part->'ordinals'
                   OR v_old_part->>'partition_digest' IS DISTINCT FROM v_new_part->>'partition_digest' THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='sealed partition identity, ordinals and digest are immutable';
                END IF;
                IF v_old_part->>'authorization_state'='blocked' AND v_new_part IS DISTINCT FROM v_old_part THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='blocked merchant partition is immutable';
                END IF;
                IF v_old_part->>'authorization_state'='active'
                   AND v_new_part->>'authorization_state' NOT IN ('active','blocked') THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='merchant partition may only transition active to blocked';
                END IF;
                IF v_old_part->>'authorization_state'='active'
                   AND v_new_part->>'authorization_state'='active'
                   AND v_new_part IS DISTINCT FROM v_old_part THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='active partition metadata is immutable';
                END IF;
            END LOOP;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_selection_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        IF EXISTS (SELECT 1 FROM app.meli_copy_batches b WHERE b.owner_user_id=OLD.owner_user_id AND b.id=OLD.batch_id) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selections are retained with their batch';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id
       OR NEW.batch_id IS DISTINCT FROM OLD.batch_id
       OR NEW.ordinal IS DISTINCT FROM OLD.ordinal
       OR NEW.store_id IS DISTINCT FROM OLD.store_id
       OR NEW.site_id IS DISTINCT FROM OLD.site_id
       OR NEW.logistic_type IS DISTINCT FROM OLD.logistic_type
       OR NEW.item_id IS DISTINCT FROM OLD.item_id
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection coordinates are immutable';
    END IF;
    IF OLD.group_id IS NOT NULL AND NEW.group_id IS DISTINCT FROM OLD.group_id THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection group assignment is immutable';
    END IF;
    IF OLD.merchant_id IS NOT NULL AND NEW.merchant_id IS DISTINCT FROM OLD.merchant_id THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection merchant assignment is immutable';
    END IF;
    IF OLD.identity_model IS NOT NULL AND
       (NEW.identity_model IS DISTINCT FROM OLD.identity_model OR NEW.identity_key IS DISTINCT FROM OLD.identity_key) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection identity assignment is immutable';
    END IF;
    IF OLD.evidence_digest IS NOT NULL AND
       (NEW.evidence_digest IS DISTINCT FROM OLD.evidence_digest
        OR NEW.evidence_version IS DISTINCT FROM OLD.evidence_version
        OR NEW.identity_evidence IS DISTINCT FROM OLD.identity_evidence) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='selected identity evidence is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_group_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        IF EXISTS (SELECT 1 FROM app.meli_copy_batches b WHERE b.owner_user_id=OLD.owner_user_id AND b.id=OLD.batch_id) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy groups are retained with their batch';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id
       OR NEW.batch_id IS DISTINCT FROM OLD.batch_id
       OR NEW.merchant_id IS DISTINCT FROM OLD.merchant_id
       OR NEW.identity_model IS DISTINCT FROM OLD.identity_model
       OR NEW.identity_key IS DISTINCT FROM OLD.identity_key
       OR NEW.representative_ordinal IS DISTINCT FROM OLD.representative_ordinal
       OR NEW.plan_revision IS DISTINCT FROM OLD.plan_revision
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy group identity and plan are immutable';
    END IF;
    IF OLD.evidence_digest IS NOT NULL AND NEW.evidence_digest IS DISTINCT FROM OLD.evidence_digest THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy group evidence digest is immutable';
    END IF;
    IF OLD.planning_identity_evidence IS NOT NULL
       AND NEW.planning_identity_evidence IS DISTINCT FROM OLD.planning_identity_evidence
       AND NOT (NEW.state='completed' AND NEW.planning_identity_evidence IS NULL) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='planning identity evidence is immutable except atomic final transfer';
    END IF;
    IF OLD.state<>'released' AND NEW.state IS DISTINCT FROM OLD.state THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='terminal copy group state is immutable';
    END IF;
    IF OLD.state='released' AND NEW.state NOT IN ('released','completed','needs_review','cancelled') THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='released copy group has no blocked transition';
    END IF;
    IF OLD.finished_at IS NOT NULL AND NEW.finished_at IS DISTINCT FROM OLD.finished_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy group finish time is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_task_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        IF NEW.task_kind IS DISTINCT FROM OLD.task_kind
           OR NEW.batch_id IS DISTINCT FROM OLD.batch_id
           OR NEW.batch_group_id IS DISTINCT FROM OLD.batch_group_id
           OR NEW.request_id IS DISTINCT FROM OLD.request_id THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy task kind and batch association are immutable';
        END IF;
        IF NEW.provider_get_attempts_reserved < OLD.provider_get_attempts_reserved THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='provider GET reservation counter is monotonic';
        END IF;
        IF OLD.settlement_reason IS NOT NULL AND NEW.settlement_reason IS DISTINCT FROM OLD.settlement_reason
           AND NOT (NEW.state IN ('needs_review','completed','cancelled','resolved') AND NEW.settlement_reason IS NULL) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='settlement reason is immutable until terminal settlement';
        END IF;
        IF OLD.identity_recovery_state='block_required'
           AND NEW.identity_recovery_state IS DISTINCT FROM OLD.identity_recovery_state
           AND NOT (NEW.state IN ('needs_review','completed','cancelled','resolved') AND NEW.identity_recovery_state IS NULL) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='block_required cannot be downgraded';
        END IF;
        IF OLD.identity_recovery_state='pending'
           AND NEW.identity_recovery_state IS DISTINCT FROM OLD.identity_recovery_state
           AND NEW.identity_recovery_state NOT IN ('block_required')
           AND NOT (NEW.state IN ('needs_review','completed','cancelled','resolved') AND NEW.identity_recovery_state IS NULL) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='pending identity recovery can only escalate or terminally clear';
        END IF;
        IF OLD.identity_recovery_state IS NOT NULL
           AND NEW.identity_recovery_state IS NULL
           AND NEW.state NOT IN ('needs_review','completed','cancelled','resolved') THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='identity recovery marker clears only with terminal settlement';
        END IF;
    END IF;
    RETURN CASE WHEN TG_OP='DELETE' THEN OLD ELSE NEW END;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_evidence_immutable()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='final copy group evidence is immutable';
    END IF;
    IF EXISTS (SELECT 1 FROM app.meli_copy_batches b WHERE b.owner_user_id=OLD.owner_user_id AND b.id=OLD.batch_id) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='final copy group evidence is retained with its batch';
    END IF;
    RETURN OLD;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_assert(p_owner uuid, p_batch uuid)
RETURNS void
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_state text;
    v_finished_at timestamptz;
    v_cancelled_at timestamptz;
    v_coordinator_count integer;
    v_coordinator_state text;
    v_selection_count integer;
    v_completed_groups integer;
    v_active_tasks integer;
BEGIN
    SELECT state, finished_at, cancelled_at
      INTO v_state, v_finished_at, v_cancelled_at
      FROM app.meli_copy_batches
     WHERE owner_user_id=p_owner AND id=p_batch;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    SELECT count(*), min(state)
      INTO v_coordinator_count, v_coordinator_state
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND task_kind='batch_resolve';
    IF v_coordinator_count <> 1 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_exactly_one_coordinator',
            MESSAGE='every surviving copy batch must have exactly one coordinator task';
    END IF;

    SELECT count(*) INTO v_selection_count
      FROM app.meli_copy_batch_selections
     WHERE owner_user_id=p_owner AND batch_id=p_batch;
    IF v_selection_count < 2 OR v_selection_count > 100 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_selection_count',
            MESSAGE='copy batch must contain 2 to 100 normalized selections';
    END IF;

    SELECT count(*) INTO v_completed_groups
      FROM app.meli_copy_batch_groups
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND state='completed';

    SELECT count(*) INTO v_active_tasks
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch
       AND state IN ('queued','running','retry_wait');

    IF v_state IN ('completed','partial','needs_review','cancelled') AND v_active_tasks <> 0 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_no_active_terminal_tasks',
            MESSAGE='terminal copy batch cannot retain active coordinator or child tasks';
    END IF;

    IF v_state='completed' THEN
        IF v_completed_groups=0 OR EXISTS (
            SELECT 1
              FROM app.meli_copy_batch_selections s
              LEFT JOIN app.meli_copy_batch_groups g
                ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
             WHERE s.owner_user_id=p_owner AND s.batch_id=p_batch
               AND (s.state<>'grouped' OR g.id IS NULL OR g.state<>'completed')
        ) OR EXISTS (
            SELECT 1 FROM app.meli_copy_batch_groups g
             WHERE g.owner_user_id=p_owner AND g.batch_id=p_batch AND g.state<>'completed'
        ) THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_completed_coverage',
                MESSAGE='completed copy batch requires every selection to belong to a completed group';
        END IF;
        IF v_cancelled_at IS NOT NULL THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='completed copy batch cannot be cancelled';
        END IF;
    ELSIF v_state='partial' THEN
        IF v_completed_groups=0 OR NOT EXISTS (
            SELECT 1
              FROM app.meli_copy_batch_selections s
              LEFT JOIN app.meli_copy_batch_groups g
                ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
             WHERE s.owner_user_id=p_owner AND s.batch_id=p_batch
               AND (g.id IS NULL OR g.state<>'completed')
        ) THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_partial_coverage',
                MESSAGE='partial copy batch requires both successful and unsuccessful selections';
        END IF;
    ELSIF v_state='needs_review' THEN
        IF v_completed_groups<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_needs_review_without_success',
                MESSAGE='needs_review copy batch cannot contain a completed group';
        END IF;
    ELSIF v_state='cancelled' THEN
        IF v_completed_groups<>0 OR v_cancelled_at IS NULL THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_cancelled_without_success',
                MESSAGE='cancelled copy batch requires cancellation time and no completed groups';
        END IF;
    END IF;

    IF v_state='resolving' AND v_coordinator_state NOT IN ('queued','running','retry_wait') THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='resolving batch requires an active coordinator';
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_group_assert(p_owner uuid, p_batch uuid, p_group uuid)
RETURNS void
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_state text;
    v_merchant text;
    v_model text;
    v_key text;
    v_representative integer;
    v_evidence_digest text;
    v_planning jsonb;
    v_child_count integer;
    v_child_state text;
    v_evidence_count integer;
    v_final_digest text;
    v_selection_count integer;
    v_min_ordinal integer;
    v_bad_selection_count integer;
    v_bad_state_count integer;
BEGIN
    SELECT state, merchant_id, identity_model, identity_key, representative_ordinal,
           evidence_digest, planning_identity_evidence
      INTO v_state, v_merchant, v_model, v_key, v_representative, v_evidence_digest, v_planning
      FROM app.meli_copy_batch_groups
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND id=p_group;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    SELECT count(*), min(state)
      INTO v_child_count, v_child_state
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch
       AND batch_group_id=p_group AND task_kind='batch_group_copy';

    SELECT count(*), min(evidence_digest)
      INTO v_evidence_count, v_final_digest
      FROM app.meli_copy_batch_group_evidence
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group;

    SELECT count(*), min(ordinal),
           count(*) FILTER (WHERE merchant_id IS DISTINCT FROM v_merchant
                              OR identity_model IS DISTINCT FROM v_model
                              OR identity_key IS DISTINCT FROM v_key)
      INTO v_selection_count, v_min_ordinal, v_bad_selection_count
      FROM app.meli_copy_batch_selections
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group;

    IF v_selection_count=0 OR v_min_ordinal IS DISTINCT FROM v_representative
       OR v_bad_selection_count<>0 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_selection_membership',
            MESSAGE='copy group must retain its canonical representative and matching selection members';
    END IF;

    CASE v_state
    WHEN 'released' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'grouped';
        IF v_child_count<>1 OR v_child_state NOT IN ('queued','running','retry_wait')
           OR v_evidence_count<>0 OR v_evidence_digest IS NULL
           OR v_planning IS NULL OR jsonb_typeof(v_planning)<>'object'
           OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_released_matrix',
                MESSAGE='released group requires one active child, planning proof and grouped selections';
        END IF;
    WHEN 'blocked' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'needs_review';
        IF v_child_count<>0 OR v_evidence_count<>0 OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_blocked_matrix',
                MESSAGE='blocked group cannot have a child or final evidence and all members need review';
        END IF;
    WHEN 'needs_review' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'needs_review';
        IF v_child_count>1 OR (v_child_count=1 AND v_child_state<>'needs_review')
           OR v_evidence_count<>0 OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_review_matrix',
                MESSAGE='needs_review group permits only a matching review child and no final evidence';
        END IF;
    WHEN 'cancelled' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'cancelled';
        IF v_child_count>1 OR (v_child_count=1 AND v_child_state<>'cancelled')
           OR v_evidence_count<>0 OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_cancelled_matrix',
                MESSAGE='cancelled group permits only a matching cancelled child and no final evidence';
        END IF;
    WHEN 'completed' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'grouped';
        IF v_child_count<>1 OR v_child_state<>'completed'
           OR v_evidence_count<>1 OR v_final_digest IS DISTINCT FROM v_evidence_digest
           OR v_evidence_digest IS NULL OR v_planning IS NOT NULL
           OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_completed_matrix',
                MESSAGE='completed group requires one completed child and matching immutable final evidence';
        END IF;
    ELSE
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='unknown copy group state';
    END CASE;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_integrity_deferred()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_owner uuid;
    v_batch uuid;
    v_group uuid;
BEGIN
    IF TG_TABLE_NAME='meli_copy_batches' THEN
        IF TG_OP<>'INSERT' THEN
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_batch_groups' THEN
        IF TG_OP<>'INSERT' THEN
            PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.id);
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.id);
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_batch_selections' THEN
        IF TG_OP<>'INSERT' THEN
            IF OLD.group_id IS NOT NULL THEN
                PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.group_id);
            END IF;
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            IF NEW.group_id IS NOT NULL THEN
                PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.group_id);
            END IF;
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_batch_group_evidence' THEN
        IF TG_OP<>'INSERT' THEN
            PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.group_id);
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.group_id);
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_tasks' THEN
        IF TG_OP<>'INSERT' AND OLD.task_kind IN ('batch_resolve','batch_group_copy') THEN
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
            IF OLD.task_kind='batch_group_copy' THEN
                PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.batch_group_id);
            END IF;
        END IF;
        IF TG_OP<>'DELETE' AND NEW.task_kind IN ('batch_resolve','batch_group_copy') THEN
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
            IF NEW.task_kind='batch_group_copy' THEN
                PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.batch_group_id);
            END IF;
        END IF;
    END IF;
    RETURN NULL;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batches'::regclass AND tgname='meli_copy_batches_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batches_guard
            BEFORE UPDATE OR DELETE ON app.meli_copy_batches
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_batch_guard_update();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_selections'::regclass AND tgname='meli_copy_batch_selections_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batch_selections_guard
            BEFORE UPDATE OR DELETE ON app.meli_copy_batch_selections
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_selection_guard();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_groups'::regclass AND tgname='meli_copy_batch_groups_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batch_groups_guard
            BEFORE UPDATE OR DELETE ON app.meli_copy_batch_groups
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_group_guard();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_tasks'::regclass AND tgname='meli_copy_tasks_batch_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_tasks_batch_guard
            BEFORE UPDATE ON app.meli_copy_tasks
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_task_guard();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_group_evidence'::regclass AND tgname='meli_copy_batch_group_evidence_immutable' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batch_group_evidence_immutable
            BEFORE UPDATE OR DELETE ON app.meli_copy_batch_group_evidence
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_evidence_immutable();
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batches'::regclass AND tgname='meli_copy_batches_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batches_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batches
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_groups'::regclass AND tgname='meli_copy_batch_groups_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batch_groups_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batch_groups
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_selections'::regclass AND tgname='meli_copy_batch_selections_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batch_selections_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batch_selections
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_group_evidence'::regclass AND tgname='meli_copy_batch_group_evidence_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batch_group_evidence_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batch_group_evidence
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_tasks'::regclass AND tgname='meli_copy_tasks_batch_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_tasks_batch_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_tasks
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
END;
$$;
)
        OR (identity_model='up' AND identity_key IS NOT NULL AND identity_key ~ '^[0-9]{1,30}
    ),
    CHECK (
        (evidence_version IS NULL AND identity_evidence IS NULL AND evidence_digest IS NULL)
        OR (evidence_version > 0 AND jsonb_typeof(identity_evidence)='object' AND evidence_digest IS NOT NULL)
    ),
    CHECK (state <> 'grouped' OR group_id IS NOT NULL),
    CHECK (group_id IS NULL OR
        (state IN ('grouped','needs_review','cancelled')
            AND merchant_id IS NOT NULL AND identity_model IS NOT NULL AND identity_key IS NOT NULL))
);

ALTER TABLE app.meli_copy_batch_groups
    ADD CONSTRAINT meli_copy_batch_groups_representative_fk
    FOREIGN KEY(owner_user_id, batch_id, representative_ordinal)
    REFERENCES app.meli_copy_batch_selections(owner_user_id, batch_id, ordinal)
    DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE IF NOT EXISTS app.meli_copy_batch_group_evidence (
    owner_user_id uuid NOT NULL,
    batch_id uuid NOT NULL,
    group_id uuid NOT NULL,
    evidence_version integer NOT NULL CHECK (evidence_version > 0),
    identity_evidence jsonb NOT NULL CHECK (jsonb_typeof(identity_evidence)='object'),
    evidence_digest text NOT NULL CHECK (evidence_digest ~ '^[0-9a-f]{64}$'),
    final_revalidation_digest text NOT NULL CHECK (final_revalidation_digest ~ '^[0-9a-f]{64}$'),
    candidate_digest text NOT NULL CHECK (candidate_digest ~ '^[0-9a-f]{64}$'),
    observed_at timestamptz NOT NULL,
    committed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(owner_user_id, batch_id, group_id),
    FOREIGN KEY(owner_user_id, batch_id, group_id)
        REFERENCES app.meli_copy_batch_groups(owner_user_id, batch_id, id) ON DELETE CASCADE
);

ALTER TABLE app.meli_copy_batches ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_copy_batch_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_copy_batch_selections ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_copy_batch_group_evidence ENABLE ROW LEVEL SECURITY;

CREATE INDEX IF NOT EXISTS meli_copy_batches_owner_created_idx
    ON app.meli_copy_batches(owner_user_id, created_at DESC, id);
CREATE INDEX IF NOT EXISTS meli_copy_batch_selections_batch_state_idx
    ON app.meli_copy_batch_selections(owner_user_id, batch_id, state, ordinal);
CREATE INDEX IF NOT EXISTS meli_copy_batch_groups_batch_state_idx
    ON app.meli_copy_batch_groups(owner_user_id, batch_id, state, id);

-- Add the task-kind columns without changing any existing single-copy row.
ALTER TABLE app.meli_copy_tasks
    ADD COLUMN IF NOT EXISTS task_kind text NOT NULL DEFAULT 'single_copy',
    ADD COLUMN IF NOT EXISTS batch_id uuid,
    ADD COLUMN IF NOT EXISTS batch_group_id uuid,
    ADD COLUMN IF NOT EXISTS provider_get_attempts_reserved integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS identity_recovery_state text,
    ADD COLUMN IF NOT EXISTS settlement_reason text;

-- Replace only the three 0039 checks whose frozen terminal matrix gains
-- batch_resolve/resolved. Identify old auto-named checks by their definitions,
-- not by conname or the removed pg_constraint.consrc field.
DO $$
DECLARE
    v_constraint record;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_state_v2_check') THEN
        FOR v_constraint IN
            SELECT conname, pg_get_constraintdef(oid) AS definition
            FROM pg_constraint
            WHERE conrelid='app.meli_copy_tasks'::regclass AND contype='c'
        LOOP
            IF v_constraint.definition LIKE '%queued%'
               AND v_constraint.definition LIKE '%retry_wait%'
               AND v_constraint.definition LIKE '%cancelled%'
               AND v_constraint.definition LIKE '%state%'
               AND v_constraint.definition NOT LIKE '%resolved%' THEN
                EXECUTE format('ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT %I', v_constraint.conname);
            END IF;
        END LOOP;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_state_v2_check
            CHECK (state IN ('queued','running','retry_wait','needs_review','completed','cancelled','resolved'))
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_state_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_state_v2_check;
    END IF;
END;
$$;

DO $$
DECLARE
    v_constraint record;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_finished_at_null_v2_check') THEN
        FOR v_constraint IN
            SELECT conname, pg_get_constraintdef(oid) AS definition
            FROM pg_constraint
            WHERE conrelid='app.meli_copy_tasks'::regclass AND contype='c'
        LOOP
            IF v_constraint.definition LIKE '%finished_at%'
               AND v_constraint.definition LIKE '%state%'
               AND v_constraint.definition NOT LIKE '%resolved%' THEN
                EXECUTE format('ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT %I', v_constraint.conname);
            END IF;
        END LOOP;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_finished_at_null_v2_check
            CHECK (state NOT IN ('completed','needs_review','cancelled','resolved') OR finished_at IS NOT NULL)
            NOT VALID;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_finished_at_active_v2_check
            CHECK (state IN ('completed','needs_review','cancelled','resolved') OR finished_at IS NULL)
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_finished_at_null_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_finished_at_null_v2_check;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_finished_at_active_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_finished_at_active_v2_check;
    END IF;
END;
$$;

DO $$
DECLARE
    v_constraint record;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_terminal_checkpoint_v2_check') THEN
        FOR v_constraint IN
            SELECT conname, pg_get_constraintdef(oid) AS definition
            FROM pg_constraint
            WHERE conrelid='app.meli_copy_tasks'::regclass AND contype='c'
        LOOP
            IF v_constraint.definition LIKE '%checkpoint%'
               AND v_constraint.definition LIKE '%state%'
               AND v_constraint.definition NOT LIKE '%resolved%' THEN
                EXECUTE format('ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT %I', v_constraint.conname);
            END IF;
        END LOOP;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_terminal_checkpoint_v2_check
            CHECK (state NOT IN ('completed','needs_review','cancelled','resolved') OR checkpoint IS NULL)
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_terminal_checkpoint_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_terminal_checkpoint_v2_check;
    END IF;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_owner_fk') THEN
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_batch_owner_fk
            FOREIGN KEY(owner_user_id, batch_id)
            REFERENCES app.meli_copy_batches(owner_user_id, id)
            ON DELETE CASCADE NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_owner_fk' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_batch_owner_fk;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_group_owner_fk') THEN
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_batch_group_owner_fk
            FOREIGN KEY(owner_user_id, batch_id, batch_group_id)
            REFERENCES app.meli_copy_batch_groups(owner_user_id, batch_id, id)
            ON DELETE CASCADE NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_group_owner_fk' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_batch_group_owner_fk;
    END IF;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_state_check') THEN
        ALTER TABLE app.meli_copy_tasks ADD CONSTRAINT meli_copy_tasks_kind_state_check CHECK (
            (task_kind='single_copy' AND state IN ('queued','running','retry_wait','needs_review','completed','cancelled'))
            OR (task_kind='batch_resolve' AND state IN ('queued','running','retry_wait','needs_review','resolved','cancelled'))
            OR (task_kind='batch_group_copy' AND state IN ('queued','running','retry_wait','needs_review','completed','cancelled'))
        ) NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_state_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_kind_state_check;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_association_check') THEN
        ALTER TABLE app.meli_copy_tasks ADD CONSTRAINT meli_copy_tasks_kind_association_check CHECK (
            (task_kind='single_copy'
                AND batch_id IS NULL AND batch_group_id IS NULL
                AND request_id IS NOT NULL AND settlement_reason IS NULL
                AND identity_recovery_state IS NULL AND provider_get_attempts_reserved=0)
            OR
            (task_kind='batch_resolve'
                AND batch_id IS NOT NULL AND batch_group_id IS NULL
                AND request_id=batch_id AND product_id IS NULL
                AND settlement_reason IS NULL OR
                (task_kind='batch_resolve' AND batch_id IS NOT NULL AND batch_group_id IS NULL
                    AND request_id=batch_id AND product_id IS NULL AND settlement_reason='retry_exhausted'
                    AND state IN ('running','retry_wait'))
            )
            OR
            (task_kind='batch_group_copy'
                AND batch_id IS NOT NULL AND batch_group_id IS NOT NULL
                AND request_id=batch_group_id
                AND (settlement_reason IS NULL OR settlement_reason IN ('retry_exhausted','uptin_migration_deadline'))
                AND (settlement_reason IS NULL OR state IN ('running','retry_wait'))
                AND (identity_recovery_state IS NULL OR
                    (identity_recovery_state IN ('pending','block_required') AND state IN ('running','retry_wait')))
            )
        ) NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_association_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_kind_association_check;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_provider_get_attempts_check') THEN
        ALTER TABLE app.meli_copy_tasks ADD CONSTRAINT meli_copy_tasks_provider_get_attempts_check
            CHECK (provider_get_attempts_reserved BETWEEN 0 AND 4096
                AND (task_kind='batch_group_copy' OR provider_get_attempts_reserved=0))
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_provider_get_attempts_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_provider_get_attempts_check;
    END IF;
END;
$$;

CREATE UNIQUE INDEX IF NOT EXISTS meli_copy_tasks_one_coordinator_idx
    ON app.meli_copy_tasks(owner_user_id, batch_id)
    WHERE task_kind='batch_resolve' AND batch_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS meli_copy_tasks_one_group_child_idx
    ON app.meli_copy_tasks(batch_group_id)
    WHERE task_kind='batch_group_copy' AND batch_group_id IS NOT NULL;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_guard_update()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_old_parts jsonb;
    v_new_parts jsonb;
    v_old_part jsonb;
    v_new_part jsonb;
    v_old_count integer;
    v_new_count integer;
    v_index integer;
BEGIN
    IF TG_OP='DELETE' THEN
        IF EXISTS (SELECT 1 FROM app.users WHERE id=OLD.owner_user_id) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batches are retained until owner deletion';
        END IF;
        RETURN OLD;
    END IF;

    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id
       OR NEW.request_id IS DISTINCT FROM OLD.request_id
       OR NEW.payload_digest IS DISTINCT FROM OLD.payload_digest
       OR NEW.plan_revision IS DISTINCT FROM OLD.plan_revision
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch identity and plan are immutable';
    END IF;
    IF NEW.provider_get_attempts_reserved < OLD.provider_get_attempts_reserved
       OR NEW.identity_evidence_bytes < OLD.identity_evidence_bytes THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch counters are monotonic';
    END IF;
    IF OLD.cancelled_at IS NOT NULL AND NEW.cancelled_at IS DISTINCT FROM OLD.cancelled_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch cancellation time is immutable';
    END IF;
    IF OLD.finished_at IS NOT NULL AND NEW.finished_at IS DISTINCT FROM OLD.finished_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch finish time is immutable';
    END IF;
    IF OLD.state IN ('completed','partial','needs_review','cancelled') AND NEW.state IS DISTINCT FROM OLD.state THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='terminal copy batch state is immutable';
    END IF;
    IF OLD.state='copying' AND NEW.state='resolving' THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch state cannot regress';
    END IF;

    IF NEW.sealed_merchant_partitions IS DISTINCT FROM OLD.sealed_merchant_partitions THEN
        v_old_parts := OLD.sealed_merchant_partitions->'partitions';
        v_new_parts := NEW.sealed_merchant_partitions->'partitions';
        v_old_count := jsonb_array_length(v_old_parts);
        v_new_count := jsonb_array_length(v_new_parts);
        IF NEW.sealed_merchant_partitions->>'version' IS DISTINCT FROM OLD.sealed_merchant_partitions->>'version'
           OR v_new_count < v_old_count THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='sealed merchant partitions are append-only';
        END IF;
        IF v_old_count > 0 THEN
            FOR v_index IN 0..v_old_count-1 LOOP
                v_old_part := v_old_parts->v_index;
                v_new_part := v_new_parts->v_index;
                IF v_old_part->>'merchant_id' IS DISTINCT FROM v_new_part->>'merchant_id'
                   OR v_old_part->'ordinals' IS DISTINCT FROM v_new_part->'ordinals'
                   OR v_old_part->>'partition_digest' IS DISTINCT FROM v_new_part->>'partition_digest' THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='sealed partition identity, ordinals and digest are immutable';
                END IF;
                IF v_old_part->>'authorization_state'='blocked' AND v_new_part IS DISTINCT FROM v_old_part THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='blocked merchant partition is immutable';
                END IF;
                IF v_old_part->>'authorization_state'='active'
                   AND v_new_part->>'authorization_state' NOT IN ('active','blocked') THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='merchant partition may only transition active to blocked';
                END IF;
                IF v_old_part->>'authorization_state'='active'
                   AND v_new_part->>'authorization_state'='active'
                   AND v_new_part IS DISTINCT FROM v_old_part THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='active partition metadata is immutable';
                END IF;
            END LOOP;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_selection_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        IF EXISTS (SELECT 1 FROM app.meli_copy_batches b WHERE b.owner_user_id=OLD.owner_user_id AND b.id=OLD.batch_id) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selections are retained with their batch';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id
       OR NEW.batch_id IS DISTINCT FROM OLD.batch_id
       OR NEW.ordinal IS DISTINCT FROM OLD.ordinal
       OR NEW.store_id IS DISTINCT FROM OLD.store_id
       OR NEW.site_id IS DISTINCT FROM OLD.site_id
       OR NEW.logistic_type IS DISTINCT FROM OLD.logistic_type
       OR NEW.item_id IS DISTINCT FROM OLD.item_id
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection coordinates are immutable';
    END IF;
    IF OLD.group_id IS NOT NULL AND NEW.group_id IS DISTINCT FROM OLD.group_id THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection group assignment is immutable';
    END IF;
    IF OLD.merchant_id IS NOT NULL AND NEW.merchant_id IS DISTINCT FROM OLD.merchant_id THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection merchant assignment is immutable';
    END IF;
    IF OLD.identity_model IS NOT NULL AND
       (NEW.identity_model IS DISTINCT FROM OLD.identity_model OR NEW.identity_key IS DISTINCT FROM OLD.identity_key) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection identity assignment is immutable';
    END IF;
    IF OLD.evidence_digest IS NOT NULL AND
       (NEW.evidence_digest IS DISTINCT FROM OLD.evidence_digest
        OR NEW.evidence_version IS DISTINCT FROM OLD.evidence_version
        OR NEW.identity_evidence IS DISTINCT FROM OLD.identity_evidence) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='selected identity evidence is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_group_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        IF EXISTS (SELECT 1 FROM app.meli_copy_batches b WHERE b.owner_user_id=OLD.owner_user_id AND b.id=OLD.batch_id) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy groups are retained with their batch';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id
       OR NEW.batch_id IS DISTINCT FROM OLD.batch_id
       OR NEW.merchant_id IS DISTINCT FROM OLD.merchant_id
       OR NEW.identity_model IS DISTINCT FROM OLD.identity_model
       OR NEW.identity_key IS DISTINCT FROM OLD.identity_key
       OR NEW.representative_ordinal IS DISTINCT FROM OLD.representative_ordinal
       OR NEW.plan_revision IS DISTINCT FROM OLD.plan_revision
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy group identity and plan are immutable';
    END IF;
    IF OLD.evidence_digest IS NOT NULL AND NEW.evidence_digest IS DISTINCT FROM OLD.evidence_digest THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy group evidence digest is immutable';
    END IF;
    IF OLD.planning_identity_evidence IS NOT NULL
       AND NEW.planning_identity_evidence IS DISTINCT FROM OLD.planning_identity_evidence
       AND NOT (NEW.state='completed' AND NEW.planning_identity_evidence IS NULL) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='planning identity evidence is immutable except atomic final transfer';
    END IF;
    IF OLD.state<>'released' AND NEW.state IS DISTINCT FROM OLD.state THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='terminal copy group state is immutable';
    END IF;
    IF OLD.state='released' AND NEW.state NOT IN ('released','completed','needs_review','cancelled') THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='released copy group has no blocked transition';
    END IF;
    IF OLD.finished_at IS NOT NULL AND NEW.finished_at IS DISTINCT FROM OLD.finished_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy group finish time is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_task_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        IF NEW.task_kind IS DISTINCT FROM OLD.task_kind
           OR NEW.batch_id IS DISTINCT FROM OLD.batch_id
           OR NEW.batch_group_id IS DISTINCT FROM OLD.batch_group_id
           OR NEW.request_id IS DISTINCT FROM OLD.request_id THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy task kind and batch association are immutable';
        END IF;
        IF NEW.provider_get_attempts_reserved < OLD.provider_get_attempts_reserved THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='provider GET reservation counter is monotonic';
        END IF;
        IF OLD.settlement_reason IS NOT NULL AND NEW.settlement_reason IS DISTINCT FROM OLD.settlement_reason
           AND NOT (NEW.state IN ('needs_review','completed','cancelled','resolved') AND NEW.settlement_reason IS NULL) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='settlement reason is immutable until terminal settlement';
        END IF;
        IF OLD.identity_recovery_state='block_required'
           AND NEW.identity_recovery_state IS DISTINCT FROM OLD.identity_recovery_state
           AND NOT (NEW.state IN ('needs_review','completed','cancelled','resolved') AND NEW.identity_recovery_state IS NULL) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='block_required cannot be downgraded';
        END IF;
        IF OLD.identity_recovery_state='pending'
           AND NEW.identity_recovery_state IS DISTINCT FROM OLD.identity_recovery_state
           AND NEW.identity_recovery_state NOT IN ('block_required')
           AND NOT (NEW.state IN ('needs_review','completed','cancelled','resolved') AND NEW.identity_recovery_state IS NULL) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='pending identity recovery can only escalate or terminally clear';
        END IF;
        IF OLD.identity_recovery_state IS NOT NULL
           AND NEW.identity_recovery_state IS NULL
           AND NEW.state NOT IN ('needs_review','completed','cancelled','resolved') THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='identity recovery marker clears only with terminal settlement';
        END IF;
    END IF;
    RETURN CASE WHEN TG_OP='DELETE' THEN OLD ELSE NEW END;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_evidence_immutable()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='final copy group evidence is immutable';
    END IF;
    IF EXISTS (SELECT 1 FROM app.meli_copy_batches b WHERE b.owner_user_id=OLD.owner_user_id AND b.id=OLD.batch_id) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='final copy group evidence is retained with its batch';
    END IF;
    RETURN OLD;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_assert(p_owner uuid, p_batch uuid)
RETURNS void
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_state text;
    v_finished_at timestamptz;
    v_cancelled_at timestamptz;
    v_coordinator_count integer;
    v_coordinator_state text;
    v_selection_count integer;
    v_completed_groups integer;
    v_active_tasks integer;
BEGIN
    SELECT state, finished_at, cancelled_at
      INTO v_state, v_finished_at, v_cancelled_at
      FROM app.meli_copy_batches
     WHERE owner_user_id=p_owner AND id=p_batch;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    SELECT count(*), min(state)
      INTO v_coordinator_count, v_coordinator_state
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND task_kind='batch_resolve';
    IF v_coordinator_count <> 1 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_exactly_one_coordinator',
            MESSAGE='every surviving copy batch must have exactly one coordinator task';
    END IF;

    SELECT count(*) INTO v_selection_count
      FROM app.meli_copy_batch_selections
     WHERE owner_user_id=p_owner AND batch_id=p_batch;
    IF v_selection_count < 2 OR v_selection_count > 100 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_selection_count',
            MESSAGE='copy batch must contain 2 to 100 normalized selections';
    END IF;

    SELECT count(*) INTO v_completed_groups
      FROM app.meli_copy_batch_groups
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND state='completed';

    SELECT count(*) INTO v_active_tasks
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch
       AND state IN ('queued','running','retry_wait');

    IF v_state IN ('completed','partial','needs_review','cancelled') AND v_active_tasks <> 0 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_no_active_terminal_tasks',
            MESSAGE='terminal copy batch cannot retain active coordinator or child tasks';
    END IF;

    IF v_state='completed' THEN
        IF v_completed_groups=0 OR EXISTS (
            SELECT 1
              FROM app.meli_copy_batch_selections s
              LEFT JOIN app.meli_copy_batch_groups g
                ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
             WHERE s.owner_user_id=p_owner AND s.batch_id=p_batch
               AND (s.state<>'grouped' OR g.id IS NULL OR g.state<>'completed')
        ) OR EXISTS (
            SELECT 1 FROM app.meli_copy_batch_groups g
             WHERE g.owner_user_id=p_owner AND g.batch_id=p_batch AND g.state<>'completed'
        ) THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_completed_coverage',
                MESSAGE='completed copy batch requires every selection to belong to a completed group';
        END IF;
        IF v_cancelled_at IS NOT NULL THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='completed copy batch cannot be cancelled';
        END IF;
    ELSIF v_state='partial' THEN
        IF v_completed_groups=0 OR NOT EXISTS (
            SELECT 1
              FROM app.meli_copy_batch_selections s
              LEFT JOIN app.meli_copy_batch_groups g
                ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
             WHERE s.owner_user_id=p_owner AND s.batch_id=p_batch
               AND (g.id IS NULL OR g.state<>'completed')
        ) THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_partial_coverage',
                MESSAGE='partial copy batch requires both successful and unsuccessful selections';
        END IF;
    ELSIF v_state='needs_review' THEN
        IF v_completed_groups<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_needs_review_without_success',
                MESSAGE='needs_review copy batch cannot contain a completed group';
        END IF;
    ELSIF v_state='cancelled' THEN
        IF v_completed_groups<>0 OR v_cancelled_at IS NULL THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_cancelled_without_success',
                MESSAGE='cancelled copy batch requires cancellation time and no completed groups';
        END IF;
    END IF;

    IF v_state='resolving' AND v_coordinator_state NOT IN ('queued','running','retry_wait') THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='resolving batch requires an active coordinator';
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_group_assert(p_owner uuid, p_batch uuid, p_group uuid)
RETURNS void
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_state text;
    v_merchant text;
    v_model text;
    v_key text;
    v_representative integer;
    v_evidence_digest text;
    v_planning jsonb;
    v_child_count integer;
    v_child_state text;
    v_evidence_count integer;
    v_final_digest text;
    v_selection_count integer;
    v_min_ordinal integer;
    v_bad_selection_count integer;
    v_bad_state_count integer;
BEGIN
    SELECT state, merchant_id, identity_model, identity_key, representative_ordinal,
           evidence_digest, planning_identity_evidence
      INTO v_state, v_merchant, v_model, v_key, v_representative, v_evidence_digest, v_planning
      FROM app.meli_copy_batch_groups
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND id=p_group;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    SELECT count(*), min(state)
      INTO v_child_count, v_child_state
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch
       AND batch_group_id=p_group AND task_kind='batch_group_copy';

    SELECT count(*), min(evidence_digest)
      INTO v_evidence_count, v_final_digest
      FROM app.meli_copy_batch_group_evidence
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group;

    SELECT count(*), min(ordinal),
           count(*) FILTER (WHERE merchant_id IS DISTINCT FROM v_merchant
                              OR identity_model IS DISTINCT FROM v_model
                              OR identity_key IS DISTINCT FROM v_key)
      INTO v_selection_count, v_min_ordinal, v_bad_selection_count
      FROM app.meli_copy_batch_selections
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group;

    IF v_selection_count=0 OR v_min_ordinal IS DISTINCT FROM v_representative
       OR v_bad_selection_count<>0 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_selection_membership',
            MESSAGE='copy group must retain its canonical representative and matching selection members';
    END IF;

    CASE v_state
    WHEN 'released' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'grouped';
        IF v_child_count<>1 OR v_child_state NOT IN ('queued','running','retry_wait')
           OR v_evidence_count<>0 OR v_evidence_digest IS NULL
           OR v_planning IS NULL OR jsonb_typeof(v_planning)<>'object'
           OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_released_matrix',
                MESSAGE='released group requires one active child, planning proof and grouped selections';
        END IF;
    WHEN 'blocked' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'needs_review';
        IF v_child_count<>0 OR v_evidence_count<>0 OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_blocked_matrix',
                MESSAGE='blocked group cannot have a child or final evidence and all members need review';
        END IF;
    WHEN 'needs_review' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'needs_review';
        IF v_child_count>1 OR (v_child_count=1 AND v_child_state<>'needs_review')
           OR v_evidence_count<>0 OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_review_matrix',
                MESSAGE='needs_review group permits only a matching review child and no final evidence';
        END IF;
    WHEN 'cancelled' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'cancelled';
        IF v_child_count>1 OR (v_child_count=1 AND v_child_state<>'cancelled')
           OR v_evidence_count<>0 OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_cancelled_matrix',
                MESSAGE='cancelled group permits only a matching cancelled child and no final evidence';
        END IF;
    WHEN 'completed' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'grouped';
        IF v_child_count<>1 OR v_child_state<>'completed'
           OR v_evidence_count<>1 OR v_final_digest IS DISTINCT FROM v_evidence_digest
           OR v_evidence_digest IS NULL OR v_planning IS NOT NULL
           OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_completed_matrix',
                MESSAGE='completed group requires one completed child and matching immutable final evidence';
        END IF;
    ELSE
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='unknown copy group state';
    END CASE;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_integrity_deferred()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_owner uuid;
    v_batch uuid;
    v_group uuid;
BEGIN
    IF TG_TABLE_NAME='meli_copy_batches' THEN
        IF TG_OP<>'INSERT' THEN
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_batch_groups' THEN
        IF TG_OP<>'INSERT' THEN
            PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.id);
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.id);
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_batch_selections' THEN
        IF TG_OP<>'INSERT' THEN
            IF OLD.group_id IS NOT NULL THEN
                PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.group_id);
            END IF;
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            IF NEW.group_id IS NOT NULL THEN
                PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.group_id);
            END IF;
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_batch_group_evidence' THEN
        IF TG_OP<>'INSERT' THEN
            PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.group_id);
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.group_id);
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_tasks' THEN
        IF TG_OP<>'INSERT' AND OLD.task_kind IN ('batch_resolve','batch_group_copy') THEN
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
            IF OLD.task_kind='batch_group_copy' THEN
                PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.batch_group_id);
            END IF;
        END IF;
        IF TG_OP<>'DELETE' AND NEW.task_kind IN ('batch_resolve','batch_group_copy') THEN
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
            IF NEW.task_kind='batch_group_copy' THEN
                PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.batch_group_id);
            END IF;
        END IF;
    END IF;
    RETURN NULL;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batches'::regclass AND tgname='meli_copy_batches_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batches_guard
            BEFORE UPDATE OR DELETE ON app.meli_copy_batches
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_batch_guard_update();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_selections'::regclass AND tgname='meli_copy_batch_selections_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batch_selections_guard
            BEFORE UPDATE OR DELETE ON app.meli_copy_batch_selections
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_selection_guard();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_groups'::regclass AND tgname='meli_copy_batch_groups_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batch_groups_guard
            BEFORE UPDATE OR DELETE ON app.meli_copy_batch_groups
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_group_guard();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_tasks'::regclass AND tgname='meli_copy_tasks_batch_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_tasks_batch_guard
            BEFORE UPDATE ON app.meli_copy_tasks
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_task_guard();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_group_evidence'::regclass AND tgname='meli_copy_batch_group_evidence_immutable' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batch_group_evidence_immutable
            BEFORE UPDATE OR DELETE ON app.meli_copy_batch_group_evidence
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_evidence_immutable();
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batches'::regclass AND tgname='meli_copy_batches_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batches_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batches
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_groups'::regclass AND tgname='meli_copy_batch_groups_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batch_groups_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batch_groups
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_selections'::regclass AND tgname='meli_copy_batch_selections_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batch_selections_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batch_selections
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_group_evidence'::regclass AND tgname='meli_copy_batch_group_evidence_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batch_group_evidence_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batch_group_evidence
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_tasks'::regclass AND tgname='meli_copy_tasks_batch_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_tasks_batch_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_tasks
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
END;
$$;
)
    ),
    CHECK (
        (evidence_version IS NULL AND identity_evidence IS NULL AND evidence_digest IS NULL)
        OR (evidence_version > 0 AND jsonb_typeof(identity_evidence)='object' AND evidence_digest IS NOT NULL)
    ),
    CHECK (state <> 'grouped' OR group_id IS NOT NULL),
    CHECK (group_id IS NULL OR
        (state IN ('grouped','needs_review','cancelled')
            AND merchant_id IS NOT NULL AND identity_model IS NOT NULL AND identity_key IS NOT NULL))
);

ALTER TABLE app.meli_copy_batch_groups
    ADD CONSTRAINT meli_copy_batch_groups_representative_fk
    FOREIGN KEY(owner_user_id, batch_id, representative_ordinal)
    REFERENCES app.meli_copy_batch_selections(owner_user_id, batch_id, ordinal)
    DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE IF NOT EXISTS app.meli_copy_batch_group_evidence (
    owner_user_id uuid NOT NULL,
    batch_id uuid NOT NULL,
    group_id uuid NOT NULL,
    evidence_version integer NOT NULL CHECK (evidence_version > 0),
    identity_evidence jsonb NOT NULL CHECK (jsonb_typeof(identity_evidence)='object'),
    evidence_digest text NOT NULL CHECK (evidence_digest ~ '^[0-9a-f]{64}$'),
    final_revalidation_digest text NOT NULL CHECK (final_revalidation_digest ~ '^[0-9a-f]{64}$'),
    candidate_digest text NOT NULL CHECK (candidate_digest ~ '^[0-9a-f]{64}$'),
    observed_at timestamptz NOT NULL,
    committed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(owner_user_id, batch_id, group_id),
    FOREIGN KEY(owner_user_id, batch_id, group_id)
        REFERENCES app.meli_copy_batch_groups(owner_user_id, batch_id, id) ON DELETE CASCADE
);

ALTER TABLE app.meli_copy_batches ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_copy_batch_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_copy_batch_selections ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_copy_batch_group_evidence ENABLE ROW LEVEL SECURITY;

CREATE INDEX IF NOT EXISTS meli_copy_batches_owner_created_idx
    ON app.meli_copy_batches(owner_user_id, created_at DESC, id);
CREATE INDEX IF NOT EXISTS meli_copy_batch_selections_batch_state_idx
    ON app.meli_copy_batch_selections(owner_user_id, batch_id, state, ordinal);
CREATE INDEX IF NOT EXISTS meli_copy_batch_groups_batch_state_idx
    ON app.meli_copy_batch_groups(owner_user_id, batch_id, state, id);

-- Add the task-kind columns without changing any existing single-copy row.
ALTER TABLE app.meli_copy_tasks
    ADD COLUMN IF NOT EXISTS task_kind text NOT NULL DEFAULT 'single_copy',
    ADD COLUMN IF NOT EXISTS batch_id uuid,
    ADD COLUMN IF NOT EXISTS batch_group_id uuid,
    ADD COLUMN IF NOT EXISTS provider_get_attempts_reserved integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS identity_recovery_state text,
    ADD COLUMN IF NOT EXISTS settlement_reason text;

-- Replace only the three 0039 checks whose frozen terminal matrix gains
-- batch_resolve/resolved. Identify old auto-named checks by their definitions,
-- not by conname or the removed pg_constraint.consrc field.
DO $$
DECLARE
    v_constraint record;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_state_v2_check') THEN
        FOR v_constraint IN
            SELECT conname, pg_get_constraintdef(oid) AS definition
            FROM pg_constraint
            WHERE conrelid='app.meli_copy_tasks'::regclass AND contype='c'
        LOOP
            IF v_constraint.definition LIKE '%queued%'
               AND v_constraint.definition LIKE '%retry_wait%'
               AND v_constraint.definition LIKE '%cancelled%'
               AND v_constraint.definition LIKE '%state%'
               AND v_constraint.definition NOT LIKE '%resolved%' THEN
                EXECUTE format('ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT %I', v_constraint.conname);
            END IF;
        END LOOP;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_state_v2_check
            CHECK (state IN ('queued','running','retry_wait','needs_review','completed','cancelled','resolved'))
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_state_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_state_v2_check;
    END IF;
END;
$$;

DO $$
DECLARE
    v_constraint record;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_finished_at_null_v2_check') THEN
        FOR v_constraint IN
            SELECT conname, pg_get_constraintdef(oid) AS definition
            FROM pg_constraint
            WHERE conrelid='app.meli_copy_tasks'::regclass AND contype='c'
        LOOP
            IF v_constraint.definition LIKE '%finished_at%'
               AND v_constraint.definition LIKE '%state%'
               AND v_constraint.definition NOT LIKE '%resolved%' THEN
                EXECUTE format('ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT %I', v_constraint.conname);
            END IF;
        END LOOP;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_finished_at_null_v2_check
            CHECK (state NOT IN ('completed','needs_review','cancelled','resolved') OR finished_at IS NOT NULL)
            NOT VALID;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_finished_at_active_v2_check
            CHECK (state IN ('completed','needs_review','cancelled','resolved') OR finished_at IS NULL)
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_finished_at_null_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_finished_at_null_v2_check;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_finished_at_active_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_finished_at_active_v2_check;
    END IF;
END;
$$;

DO $$
DECLARE
    v_constraint record;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_terminal_checkpoint_v2_check') THEN
        FOR v_constraint IN
            SELECT conname, pg_get_constraintdef(oid) AS definition
            FROM pg_constraint
            WHERE conrelid='app.meli_copy_tasks'::regclass AND contype='c'
        LOOP
            IF v_constraint.definition LIKE '%checkpoint%'
               AND v_constraint.definition LIKE '%state%'
               AND v_constraint.definition NOT LIKE '%resolved%' THEN
                EXECUTE format('ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT %I', v_constraint.conname);
            END IF;
        END LOOP;
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_terminal_checkpoint_v2_check
            CHECK (state NOT IN ('completed','needs_review','cancelled','resolved') OR checkpoint IS NULL)
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_terminal_checkpoint_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_terminal_checkpoint_v2_check;
    END IF;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_owner_fk') THEN
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_batch_owner_fk
            FOREIGN KEY(owner_user_id, batch_id)
            REFERENCES app.meli_copy_batches(owner_user_id, id)
            ON DELETE CASCADE NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_owner_fk' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_batch_owner_fk;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_group_owner_fk') THEN
        ALTER TABLE app.meli_copy_tasks
            ADD CONSTRAINT meli_copy_tasks_batch_group_owner_fk
            FOREIGN KEY(owner_user_id, batch_id, batch_group_id)
            REFERENCES app.meli_copy_batch_groups(owner_user_id, batch_id, id)
            ON DELETE CASCADE NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_batch_group_owner_fk' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_batch_group_owner_fk;
    END IF;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_state_check') THEN
        ALTER TABLE app.meli_copy_tasks ADD CONSTRAINT meli_copy_tasks_kind_state_check CHECK (
            (task_kind='single_copy' AND state IN ('queued','running','retry_wait','needs_review','completed','cancelled'))
            OR (task_kind='batch_resolve' AND state IN ('queued','running','retry_wait','needs_review','resolved','cancelled'))
            OR (task_kind='batch_group_copy' AND state IN ('queued','running','retry_wait','needs_review','completed','cancelled'))
        ) NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_state_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_kind_state_check;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_association_check') THEN
        ALTER TABLE app.meli_copy_tasks ADD CONSTRAINT meli_copy_tasks_kind_association_check CHECK (
            (task_kind='single_copy'
                AND batch_id IS NULL AND batch_group_id IS NULL
                AND request_id IS NOT NULL AND settlement_reason IS NULL
                AND identity_recovery_state IS NULL AND provider_get_attempts_reserved=0)
            OR
            (task_kind='batch_resolve'
                AND batch_id IS NOT NULL AND batch_group_id IS NULL
                AND request_id=batch_id AND product_id IS NULL
                AND settlement_reason IS NULL OR
                (task_kind='batch_resolve' AND batch_id IS NOT NULL AND batch_group_id IS NULL
                    AND request_id=batch_id AND product_id IS NULL AND settlement_reason='retry_exhausted'
                    AND state IN ('running','retry_wait'))
            )
            OR
            (task_kind='batch_group_copy'
                AND batch_id IS NOT NULL AND batch_group_id IS NOT NULL
                AND request_id=batch_group_id
                AND (settlement_reason IS NULL OR settlement_reason IN ('retry_exhausted','uptin_migration_deadline'))
                AND (settlement_reason IS NULL OR state IN ('running','retry_wait'))
                AND (identity_recovery_state IS NULL OR
                    (identity_recovery_state IN ('pending','block_required') AND state IN ('running','retry_wait')))
            )
        ) NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_kind_association_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_kind_association_check;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_provider_get_attempts_check') THEN
        ALTER TABLE app.meli_copy_tasks ADD CONSTRAINT meli_copy_tasks_provider_get_attempts_check
            CHECK (provider_get_attempts_reserved BETWEEN 0 AND 4096
                AND (task_kind='batch_group_copy' OR provider_get_attempts_reserved=0))
            NOT VALID;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.meli_copy_tasks'::regclass
          AND conname='meli_copy_tasks_provider_get_attempts_check' AND NOT convalidated) THEN
        ALTER TABLE app.meli_copy_tasks VALIDATE CONSTRAINT meli_copy_tasks_provider_get_attempts_check;
    END IF;
END;
$$;

CREATE UNIQUE INDEX IF NOT EXISTS meli_copy_tasks_one_coordinator_idx
    ON app.meli_copy_tasks(owner_user_id, batch_id)
    WHERE task_kind='batch_resolve' AND batch_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS meli_copy_tasks_one_group_child_idx
    ON app.meli_copy_tasks(batch_group_id)
    WHERE task_kind='batch_group_copy' AND batch_group_id IS NOT NULL;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_guard_update()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_old_parts jsonb;
    v_new_parts jsonb;
    v_old_part jsonb;
    v_new_part jsonb;
    v_old_count integer;
    v_new_count integer;
    v_index integer;
BEGIN
    IF TG_OP='DELETE' THEN
        IF EXISTS (SELECT 1 FROM app.users WHERE id=OLD.owner_user_id) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batches are retained until owner deletion';
        END IF;
        RETURN OLD;
    END IF;

    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id
       OR NEW.request_id IS DISTINCT FROM OLD.request_id
       OR NEW.payload_digest IS DISTINCT FROM OLD.payload_digest
       OR NEW.plan_revision IS DISTINCT FROM OLD.plan_revision
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch identity and plan are immutable';
    END IF;
    IF NEW.provider_get_attempts_reserved < OLD.provider_get_attempts_reserved
       OR NEW.identity_evidence_bytes < OLD.identity_evidence_bytes THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch counters are monotonic';
    END IF;
    IF OLD.cancelled_at IS NOT NULL AND NEW.cancelled_at IS DISTINCT FROM OLD.cancelled_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch cancellation time is immutable';
    END IF;
    IF OLD.finished_at IS NOT NULL AND NEW.finished_at IS DISTINCT FROM OLD.finished_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch finish time is immutable';
    END IF;
    IF OLD.state IN ('completed','partial','needs_review','cancelled') AND NEW.state IS DISTINCT FROM OLD.state THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='terminal copy batch state is immutable';
    END IF;
    IF OLD.state='copying' AND NEW.state='resolving' THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch state cannot regress';
    END IF;

    IF NEW.sealed_merchant_partitions IS DISTINCT FROM OLD.sealed_merchant_partitions THEN
        v_old_parts := OLD.sealed_merchant_partitions->'partitions';
        v_new_parts := NEW.sealed_merchant_partitions->'partitions';
        v_old_count := jsonb_array_length(v_old_parts);
        v_new_count := jsonb_array_length(v_new_parts);
        IF NEW.sealed_merchant_partitions->>'version' IS DISTINCT FROM OLD.sealed_merchant_partitions->>'version'
           OR v_new_count < v_old_count THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='sealed merchant partitions are append-only';
        END IF;
        IF v_old_count > 0 THEN
            FOR v_index IN 0..v_old_count-1 LOOP
                v_old_part := v_old_parts->v_index;
                v_new_part := v_new_parts->v_index;
                IF v_old_part->>'merchant_id' IS DISTINCT FROM v_new_part->>'merchant_id'
                   OR v_old_part->'ordinals' IS DISTINCT FROM v_new_part->'ordinals'
                   OR v_old_part->>'partition_digest' IS DISTINCT FROM v_new_part->>'partition_digest' THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='sealed partition identity, ordinals and digest are immutable';
                END IF;
                IF v_old_part->>'authorization_state'='blocked' AND v_new_part IS DISTINCT FROM v_old_part THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='blocked merchant partition is immutable';
                END IF;
                IF v_old_part->>'authorization_state'='active'
                   AND v_new_part->>'authorization_state' NOT IN ('active','blocked') THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='merchant partition may only transition active to blocked';
                END IF;
                IF v_old_part->>'authorization_state'='active'
                   AND v_new_part->>'authorization_state'='active'
                   AND v_new_part IS DISTINCT FROM v_old_part THEN
                    RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='active partition metadata is immutable';
                END IF;
            END LOOP;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_selection_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        IF EXISTS (SELECT 1 FROM app.meli_copy_batches b WHERE b.owner_user_id=OLD.owner_user_id AND b.id=OLD.batch_id) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selections are retained with their batch';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id
       OR NEW.batch_id IS DISTINCT FROM OLD.batch_id
       OR NEW.ordinal IS DISTINCT FROM OLD.ordinal
       OR NEW.store_id IS DISTINCT FROM OLD.store_id
       OR NEW.site_id IS DISTINCT FROM OLD.site_id
       OR NEW.logistic_type IS DISTINCT FROM OLD.logistic_type
       OR NEW.item_id IS DISTINCT FROM OLD.item_id
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection coordinates are immutable';
    END IF;
    IF OLD.group_id IS NOT NULL AND NEW.group_id IS DISTINCT FROM OLD.group_id THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection group assignment is immutable';
    END IF;
    IF OLD.merchant_id IS NOT NULL AND NEW.merchant_id IS DISTINCT FROM OLD.merchant_id THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection merchant assignment is immutable';
    END IF;
    IF OLD.identity_model IS NOT NULL AND
       (NEW.identity_model IS DISTINCT FROM OLD.identity_model OR NEW.identity_key IS DISTINCT FROM OLD.identity_key) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy selection identity assignment is immutable';
    END IF;
    IF OLD.evidence_digest IS NOT NULL AND
       (NEW.evidence_digest IS DISTINCT FROM OLD.evidence_digest
        OR NEW.evidence_version IS DISTINCT FROM OLD.evidence_version
        OR NEW.identity_evidence IS DISTINCT FROM OLD.identity_evidence) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='selected identity evidence is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_group_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        IF EXISTS (SELECT 1 FROM app.meli_copy_batches b WHERE b.owner_user_id=OLD.owner_user_id AND b.id=OLD.batch_id) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy groups are retained with their batch';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id
       OR NEW.batch_id IS DISTINCT FROM OLD.batch_id
       OR NEW.merchant_id IS DISTINCT FROM OLD.merchant_id
       OR NEW.identity_model IS DISTINCT FROM OLD.identity_model
       OR NEW.identity_key IS DISTINCT FROM OLD.identity_key
       OR NEW.representative_ordinal IS DISTINCT FROM OLD.representative_ordinal
       OR NEW.plan_revision IS DISTINCT FROM OLD.plan_revision
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy group identity and plan are immutable';
    END IF;
    IF OLD.evidence_digest IS NOT NULL AND NEW.evidence_digest IS DISTINCT FROM OLD.evidence_digest THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy group evidence digest is immutable';
    END IF;
    IF OLD.planning_identity_evidence IS NOT NULL
       AND NEW.planning_identity_evidence IS DISTINCT FROM OLD.planning_identity_evidence
       AND NOT (NEW.state='completed' AND NEW.planning_identity_evidence IS NULL) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='planning identity evidence is immutable except atomic final transfer';
    END IF;
    IF OLD.state<>'released' AND NEW.state IS DISTINCT FROM OLD.state THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='terminal copy group state is immutable';
    END IF;
    IF OLD.state='released' AND NEW.state NOT IN ('released','completed','needs_review','cancelled') THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='released copy group has no blocked transition';
    END IF;
    IF OLD.finished_at IS NOT NULL AND NEW.finished_at IS DISTINCT FROM OLD.finished_at THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy group finish time is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_task_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        IF NEW.task_kind IS DISTINCT FROM OLD.task_kind
           OR NEW.batch_id IS DISTINCT FROM OLD.batch_id
           OR NEW.batch_group_id IS DISTINCT FROM OLD.batch_group_id
           OR NEW.request_id IS DISTINCT FROM OLD.request_id THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy task kind and batch association are immutable';
        END IF;
        IF NEW.provider_get_attempts_reserved < OLD.provider_get_attempts_reserved THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='provider GET reservation counter is monotonic';
        END IF;
        IF OLD.settlement_reason IS NOT NULL AND NEW.settlement_reason IS DISTINCT FROM OLD.settlement_reason
           AND NOT (NEW.state IN ('needs_review','completed','cancelled','resolved') AND NEW.settlement_reason IS NULL) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='settlement reason is immutable until terminal settlement';
        END IF;
        IF OLD.identity_recovery_state='block_required'
           AND NEW.identity_recovery_state IS DISTINCT FROM OLD.identity_recovery_state
           AND NOT (NEW.state IN ('needs_review','completed','cancelled','resolved') AND NEW.identity_recovery_state IS NULL) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='block_required cannot be downgraded';
        END IF;
        IF OLD.identity_recovery_state='pending'
           AND NEW.identity_recovery_state IS DISTINCT FROM OLD.identity_recovery_state
           AND NEW.identity_recovery_state NOT IN ('block_required')
           AND NOT (NEW.state IN ('needs_review','completed','cancelled','resolved') AND NEW.identity_recovery_state IS NULL) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='pending identity recovery can only escalate or terminally clear';
        END IF;
        IF OLD.identity_recovery_state IS NOT NULL
           AND NEW.identity_recovery_state IS NULL
           AND NEW.state NOT IN ('needs_review','completed','cancelled','resolved') THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='identity recovery marker clears only with terminal settlement';
        END IF;
    END IF;
    RETURN CASE WHEN TG_OP='DELETE' THEN OLD ELSE NEW END;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_evidence_immutable()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='final copy group evidence is immutable';
    END IF;
    IF EXISTS (SELECT 1 FROM app.meli_copy_batches b WHERE b.owner_user_id=OLD.owner_user_id AND b.id=OLD.batch_id) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='final copy group evidence is retained with its batch';
    END IF;
    RETURN OLD;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_assert(p_owner uuid, p_batch uuid)
RETURNS void
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_state text;
    v_finished_at timestamptz;
    v_cancelled_at timestamptz;
    v_coordinator_count integer;
    v_coordinator_state text;
    v_selection_count integer;
    v_completed_groups integer;
    v_active_tasks integer;
BEGIN
    SELECT state, finished_at, cancelled_at
      INTO v_state, v_finished_at, v_cancelled_at
      FROM app.meli_copy_batches
     WHERE owner_user_id=p_owner AND id=p_batch;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    SELECT count(*), min(state)
      INTO v_coordinator_count, v_coordinator_state
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND task_kind='batch_resolve';
    IF v_coordinator_count <> 1 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_exactly_one_coordinator',
            MESSAGE='every surviving copy batch must have exactly one coordinator task';
    END IF;

    SELECT count(*) INTO v_selection_count
      FROM app.meli_copy_batch_selections
     WHERE owner_user_id=p_owner AND batch_id=p_batch;
    IF v_selection_count < 2 OR v_selection_count > 100 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_selection_count',
            MESSAGE='copy batch must contain 2 to 100 normalized selections';
    END IF;

    SELECT count(*) INTO v_completed_groups
      FROM app.meli_copy_batch_groups
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND state='completed';

    SELECT count(*) INTO v_active_tasks
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch
       AND state IN ('queued','running','retry_wait');

    IF v_state IN ('completed','partial','needs_review','cancelled') AND v_active_tasks <> 0 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_no_active_terminal_tasks',
            MESSAGE='terminal copy batch cannot retain active coordinator or child tasks';
    END IF;

    IF v_state='completed' THEN
        IF v_completed_groups=0 OR EXISTS (
            SELECT 1
              FROM app.meli_copy_batch_selections s
              LEFT JOIN app.meli_copy_batch_groups g
                ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
             WHERE s.owner_user_id=p_owner AND s.batch_id=p_batch
               AND (s.state<>'grouped' OR g.id IS NULL OR g.state<>'completed')
        ) OR EXISTS (
            SELECT 1 FROM app.meli_copy_batch_groups g
             WHERE g.owner_user_id=p_owner AND g.batch_id=p_batch AND g.state<>'completed'
        ) THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_completed_coverage',
                MESSAGE='completed copy batch requires every selection to belong to a completed group';
        END IF;
        IF v_cancelled_at IS NOT NULL THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='completed copy batch cannot be cancelled';
        END IF;
    ELSIF v_state='partial' THEN
        IF v_completed_groups=0 OR NOT EXISTS (
            SELECT 1
              FROM app.meli_copy_batch_selections s
              LEFT JOIN app.meli_copy_batch_groups g
                ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
             WHERE s.owner_user_id=p_owner AND s.batch_id=p_batch
               AND (g.id IS NULL OR g.state<>'completed')
        ) THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_partial_coverage',
                MESSAGE='partial copy batch requires both successful and unsuccessful selections';
        END IF;
    ELSIF v_state='needs_review' THEN
        IF v_completed_groups<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_needs_review_without_success',
                MESSAGE='needs_review copy batch cannot contain a completed group';
        END IF;
    ELSIF v_state='cancelled' THEN
        IF v_completed_groups<>0 OR v_cancelled_at IS NULL THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_cancelled_without_success',
                MESSAGE='cancelled copy batch requires cancellation time and no completed groups';
        END IF;
    END IF;

    IF v_state='resolving' AND v_coordinator_state NOT IN ('queued','running','retry_wait') THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='resolving batch requires an active coordinator';
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_group_assert(p_owner uuid, p_batch uuid, p_group uuid)
RETURNS void
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_state text;
    v_merchant text;
    v_model text;
    v_key text;
    v_representative integer;
    v_evidence_digest text;
    v_planning jsonb;
    v_child_count integer;
    v_child_state text;
    v_evidence_count integer;
    v_final_digest text;
    v_selection_count integer;
    v_min_ordinal integer;
    v_bad_selection_count integer;
    v_bad_state_count integer;
BEGIN
    SELECT state, merchant_id, identity_model, identity_key, representative_ordinal,
           evidence_digest, planning_identity_evidence
      INTO v_state, v_merchant, v_model, v_key, v_representative, v_evidence_digest, v_planning
      FROM app.meli_copy_batch_groups
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND id=p_group;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    SELECT count(*), min(state)
      INTO v_child_count, v_child_state
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch
       AND batch_group_id=p_group AND task_kind='batch_group_copy';

    SELECT count(*), min(evidence_digest)
      INTO v_evidence_count, v_final_digest
      FROM app.meli_copy_batch_group_evidence
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group;

    SELECT count(*), min(ordinal),
           count(*) FILTER (WHERE merchant_id IS DISTINCT FROM v_merchant
                              OR identity_model IS DISTINCT FROM v_model
                              OR identity_key IS DISTINCT FROM v_key)
      INTO v_selection_count, v_min_ordinal, v_bad_selection_count
      FROM app.meli_copy_batch_selections
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group;

    IF v_selection_count=0 OR v_min_ordinal IS DISTINCT FROM v_representative
       OR v_bad_selection_count<>0 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_selection_membership',
            MESSAGE='copy group must retain its canonical representative and matching selection members';
    END IF;

    CASE v_state
    WHEN 'released' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'grouped';
        IF v_child_count<>1 OR v_child_state NOT IN ('queued','running','retry_wait')
           OR v_evidence_count<>0 OR v_evidence_digest IS NULL
           OR v_planning IS NULL OR jsonb_typeof(v_planning)<>'object'
           OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_released_matrix',
                MESSAGE='released group requires one active child, planning proof and grouped selections';
        END IF;
    WHEN 'blocked' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'needs_review';
        IF v_child_count<>0 OR v_evidence_count<>0 OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_blocked_matrix',
                MESSAGE='blocked group cannot have a child or final evidence and all members need review';
        END IF;
    WHEN 'needs_review' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'needs_review';
        IF v_child_count>1 OR (v_child_count=1 AND v_child_state<>'needs_review')
           OR v_evidence_count<>0 OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_review_matrix',
                MESSAGE='needs_review group permits only a matching review child and no final evidence';
        END IF;
    WHEN 'cancelled' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'cancelled';
        IF v_child_count>1 OR (v_child_count=1 AND v_child_state<>'cancelled')
           OR v_evidence_count<>0 OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_cancelled_matrix',
                MESSAGE='cancelled group permits only a matching cancelled child and no final evidence';
        END IF;
    WHEN 'completed' THEN
        SELECT count(*) INTO v_bad_state_count
          FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND group_id=p_group AND state<>'grouped';
        IF v_child_count<>1 OR v_child_state<>'completed'
           OR v_evidence_count<>1 OR v_final_digest IS DISTINCT FROM v_evidence_digest
           OR v_evidence_digest IS NULL OR v_planning IS NOT NULL
           OR v_bad_state_count<>0 THEN
            RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_group_completed_matrix',
                MESSAGE='completed group requires one completed child and matching immutable final evidence';
        END IF;
    ELSE
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='unknown copy group state';
    END CASE;
END;
$$;

CREATE OR REPLACE FUNCTION app.meli_copy_batch_integrity_deferred()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
DECLARE
    v_owner uuid;
    v_batch uuid;
    v_group uuid;
BEGIN
    IF TG_TABLE_NAME='meli_copy_batches' THEN
        IF TG_OP<>'INSERT' THEN
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_batch_groups' THEN
        IF TG_OP<>'INSERT' THEN
            PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.id);
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.id);
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_batch_selections' THEN
        IF TG_OP<>'INSERT' THEN
            IF OLD.group_id IS NOT NULL THEN
                PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.group_id);
            END IF;
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            IF NEW.group_id IS NOT NULL THEN
                PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.group_id);
            END IF;
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_batch_group_evidence' THEN
        IF TG_OP<>'INSERT' THEN
            PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.group_id);
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
        END IF;
        IF TG_OP<>'DELETE' THEN
            PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.group_id);
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
        END IF;
    ELSIF TG_TABLE_NAME='meli_copy_tasks' THEN
        IF TG_OP<>'INSERT' AND OLD.task_kind IN ('batch_resolve','batch_group_copy') THEN
            PERFORM app.meli_copy_batch_assert(OLD.owner_user_id, OLD.batch_id);
            IF OLD.task_kind='batch_group_copy' THEN
                PERFORM app.meli_copy_batch_group_assert(OLD.owner_user_id, OLD.batch_id, OLD.batch_group_id);
            END IF;
        END IF;
        IF TG_OP<>'DELETE' AND NEW.task_kind IN ('batch_resolve','batch_group_copy') THEN
            PERFORM app.meli_copy_batch_assert(NEW.owner_user_id, NEW.batch_id);
            IF NEW.task_kind='batch_group_copy' THEN
                PERFORM app.meli_copy_batch_group_assert(NEW.owner_user_id, NEW.batch_id, NEW.batch_group_id);
            END IF;
        END IF;
    END IF;
    RETURN NULL;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batches'::regclass AND tgname='meli_copy_batches_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batches_guard
            BEFORE UPDATE OR DELETE ON app.meli_copy_batches
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_batch_guard_update();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_selections'::regclass AND tgname='meli_copy_batch_selections_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batch_selections_guard
            BEFORE UPDATE OR DELETE ON app.meli_copy_batch_selections
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_selection_guard();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_groups'::regclass AND tgname='meli_copy_batch_groups_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batch_groups_guard
            BEFORE UPDATE OR DELETE ON app.meli_copy_batch_groups
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_group_guard();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_tasks'::regclass AND tgname='meli_copy_tasks_batch_guard' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_tasks_batch_guard
            BEFORE UPDATE ON app.meli_copy_tasks
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_task_guard();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_group_evidence'::regclass AND tgname='meli_copy_batch_group_evidence_immutable' AND NOT tgisinternal) THEN
        CREATE TRIGGER meli_copy_batch_group_evidence_immutable
            BEFORE UPDATE OR DELETE ON app.meli_copy_batch_group_evidence
            FOR EACH ROW EXECUTE FUNCTION app.meli_copy_evidence_immutable();
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batches'::regclass AND tgname='meli_copy_batches_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batches_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batches
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_groups'::regclass AND tgname='meli_copy_batch_groups_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batch_groups_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batch_groups
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_selections'::regclass AND tgname='meli_copy_batch_selections_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batch_selections_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batch_selections
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_batch_group_evidence'::regclass AND tgname='meli_copy_batch_group_evidence_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_batch_group_evidence_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_batch_group_evidence
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger
        WHERE tgrelid='app.meli_copy_tasks'::regclass AND tgname='meli_copy_tasks_batch_integrity_deferred' AND NOT tgisinternal) THEN
        CREATE CONSTRAINT TRIGGER meli_copy_tasks_batch_integrity_deferred
            AFTER INSERT OR UPDATE OR DELETE ON app.meli_copy_tasks
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION app.meli_copy_batch_integrity_deferred();
    END IF;
END;
$$;
