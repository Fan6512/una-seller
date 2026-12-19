-- WB-06E E1-B1 foundation only. No runtime worker or admission is enabled.
-- A fresh row is deliberately in maintenance, with contract_version=0.
-- A later B1 commit must install the full replay/worker interlock before
-- publishing a usable contract. Do not repair a missing row by resetting epoch.

DO $$
BEGIN
    IF to_regclass('app.meli_copy_worker_epoch') IS NULL THEN
        CREATE TABLE app.meli_copy_worker_epoch (
            singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
            epoch bigint NOT NULL DEFAULT 0 CHECK (epoch >= 0),
            holder_pid integer,
            holder_backend_start timestamptz,
            healthy_until timestamptz,
            mode text NOT NULL DEFAULT 'off' CHECK (mode IN ('off','drain','on')),
            policy_version bigint NOT NULL DEFAULT 0 CHECK (policy_version >= 0),
            policy_digest text NOT NULL DEFAULT '' CHECK (policy_digest = '' OR policy_digest ~ '^[0-9a-f]{64}$'),
            maintenance boolean NOT NULL DEFAULT true,
            contract_version integer NOT NULL DEFAULT 0 CHECK (contract_version >= 0),
            cooldown_until timestamptz NOT NULL DEFAULT '-infinity',
            pending_attempt_id uuid,
            pending_epoch bigint,
            pending_lane text,
            pending_task_id uuid,
            pending_started_at timestamptz,
            CHECK ((epoch = 0 AND holder_pid IS NULL AND holder_backend_start IS NULL)
                OR (epoch > 0 AND holder_pid IS NOT NULL AND holder_pid > 0 AND holder_backend_start IS NOT NULL)),
            CHECK (NOT maintenance OR (mode = 'off' AND healthy_until IS NULL)),
            CHECK (contract_version > 0 OR maintenance),
            CHECK (mode = 'off' OR (epoch > 0 AND policy_version > 0 AND policy_digest <> '')),
            CHECK ((pending_attempt_id IS NULL AND pending_epoch IS NULL AND pending_lane IS NULL
                    AND pending_task_id IS NULL AND pending_started_at IS NULL)
                OR (pending_attempt_id IS NOT NULL AND pending_epoch IS NOT NULL
                    AND pending_epoch > 0 AND pending_epoch <= epoch
                    AND pending_lane IS NOT NULL AND pending_lane IN ('single','coordinator','child')
                    AND pending_task_id IS NOT NULL AND pending_started_at IS NOT NULL))
        );
        INSERT INTO app.meli_copy_worker_epoch(singleton) VALUES (true);
    END IF;
END;
$$;

ALTER TABLE app.meli_copy_worker_epoch ENABLE ROW LEVEL SECURITY;

-- Settlement evidence is append-only and intentionally independent of Task
-- deletion. No provider payload or credential is stored here.
CREATE TABLE IF NOT EXISTS app.meli_copy_worker_send_receipts (
    attempt_id uuid PRIMARY KEY,
    pending_epoch bigint NOT NULL CHECK (pending_epoch > 0),
    lane text NOT NULL CHECK (lane IN ('single','coordinator','child')),
    task_id uuid NOT NULL,
    started_at timestamptz NOT NULL,
    resolved_epoch bigint NOT NULL CHECK (resolved_epoch >= pending_epoch),
    outcome text NOT NULL CHECK (outcome IN ('response','verified_response','verified_unsent')),
    http_status integer CHECK (http_status BETWEEN 200 AND 599),
    evidence_ref uuid,
    cooldown_until timestamptz NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK ((outcome='response' AND resolved_epoch=pending_epoch AND http_status IS NOT NULL AND evidence_ref IS NULL)
        OR (outcome='verified_response' AND http_status IS NOT NULL AND evidence_ref IS NOT NULL)
        OR (outcome='verified_unsent' AND http_status IS NULL AND evidence_ref IS NOT NULL))
);
ALTER TABLE app.meli_copy_worker_send_receipts ENABLE ROW LEVEL SECURITY;

CREATE OR REPLACE FUNCTION app.meli_copy_worker_send_receipt_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP <> 'INSERT' THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker send receipt is immutable';
    END IF;
    -- Application callers own the runtime row lock before inserting. Match
    -- exactly the pending request and current owning epoch; this is a
    -- defensive DML guard, not a defense against a privileged object owner.
    IF NOT EXISTS (
        SELECT 1 FROM app.meli_copy_worker_epoch w
        WHERE w.singleton AND w.epoch=NEW.resolved_epoch
          AND w.pending_attempt_id=NEW.attempt_id
          AND w.pending_epoch=NEW.pending_epoch AND w.pending_lane=NEW.lane
          AND w.pending_task_id=NEW.task_id AND w.pending_started_at=NEW.started_at
          AND NEW.cooldown_until>=w.cooldown_until
          AND EXISTS (
            SELECT 1 FROM pg_stat_activity a JOIN pg_locks l ON l.pid=a.pid
            WHERE a.pid=w.holder_pid AND a.backend_start=w.holder_backend_start
              AND l.locktype='advisory' AND l.granted AND l.mode='ExclusiveLock'
              AND l.database=(SELECT oid FROM pg_database WHERE datname=current_database())
              AND l.classid=1431191903::oid AND l.objid=1129271385::oid AND l.objsubid=1
          )
    ) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker send receipt must match current pending evidence';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS meli_copy_worker_send_receipt_guard ON app.meli_copy_worker_send_receipts;
CREATE TRIGGER meli_copy_worker_send_receipt_guard
    BEFORE INSERT OR UPDATE OR DELETE ON app.meli_copy_worker_send_receipts
    FOR EACH ROW EXECUTE FUNCTION app.meli_copy_worker_send_receipt_guard();
DROP TRIGGER IF EXISTS meli_copy_worker_send_receipt_no_truncate ON app.meli_copy_worker_send_receipts;
CREATE TRIGGER meli_copy_worker_send_receipt_no_truncate
    BEFORE TRUNCATE ON app.meli_copy_worker_send_receipts
    FOR EACH STATEMENT EXECUTE FUNCTION app.meli_copy_worker_send_receipt_guard();

CREATE OR REPLACE FUNCTION app.meli_copy_worker_epoch_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF TG_OP <> 'UPDATE' THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker epoch row cannot be inserted, deleted or truncated';
    END IF;
    IF NEW.singleton IS DISTINCT FROM OLD.singleton
       OR NEW.epoch < OLD.epoch
       OR NEW.epoch - OLD.epoch > 1
       OR NEW.policy_version < OLD.policy_version
       OR NEW.policy_version - OLD.policy_version > 1
       OR NEW.contract_version < OLD.contract_version
       OR NEW.cooldown_until < OLD.cooldown_until THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker epoch and watermarks are monotonic';
    END IF;
    IF NEW.epoch = OLD.epoch AND
       (NEW.holder_pid IS DISTINCT FROM OLD.holder_pid
        OR NEW.holder_backend_start IS DISTINCT FROM OLD.holder_backend_start) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker holder cannot change within an epoch';
    END IF;
    -- This is a database guard against accidental writes, not protection
    -- against an object owner who can change DDL. Runtime fencing is separate.
    -- The reserved worker lock is bigint 0x554e415f434f5059 (UNA_COPY).
    IF NEW.epoch > OLD.epoch THEN
        IF NEW.holder_pid IS DISTINCT FROM pg_backend_pid()
           OR NEW.holder_backend_start IS DISTINCT FROM
              (SELECT backend_start FROM pg_stat_activity WHERE pid=pg_backend_pid())
           OR NOT EXISTS (
              SELECT 1 FROM pg_locks WHERE locktype='advisory' AND granted
                AND mode='ExclusiveLock' AND pid=pg_backend_pid()
                AND database=(SELECT oid FROM pg_database WHERE datname=current_database())
                AND classid=1431191903::oid AND objid=1129271385::oid AND objsubid=1
           )
           OR NEW.healthy_until IS NOT NULL
           OR NEW.mode <> 'off'
           OR ROW(NEW.pending_attempt_id,NEW.pending_epoch,NEW.pending_lane,NEW.pending_task_id,NEW.pending_started_at)
              IS DISTINCT FROM
              ROW(OLD.pending_attempt_id,OLD.pending_epoch,OLD.pending_lane,OLD.pending_task_id,OLD.pending_started_at) THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker takeover requires its exclusive session lock and preserves pending evidence';
        END IF;
    END IF;
    IF NEW.policy_version = OLD.policy_version AND NEW.policy_digest IS DISTINCT FROM OLD.policy_digest THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker policy digest requires a new version';
    END IF;
    IF OLD.pending_attempt_id IS NOT NULL AND NEW.pending_attempt_id IS NOT NULL
       AND ROW(NEW.pending_attempt_id,NEW.pending_epoch,NEW.pending_lane,NEW.pending_task_id,NEW.pending_started_at)
           IS DISTINCT FROM
           ROW(OLD.pending_attempt_id,OLD.pending_epoch,OLD.pending_lane,OLD.pending_task_id,OLD.pending_started_at) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker pending request cannot be replaced';
    END IF;
    IF OLD.pending_attempt_id IS NOT NULL AND NEW.pending_attempt_id IS NULL
       AND NOT EXISTS (
          SELECT 1 FROM app.meli_copy_worker_send_receipts r
          WHERE r.attempt_id=OLD.pending_attempt_id
            AND r.pending_epoch=OLD.pending_epoch AND r.lane=OLD.pending_lane
            AND r.task_id=OLD.pending_task_id AND r.started_at=OLD.pending_started_at
            AND r.resolved_epoch=NEW.epoch AND r.cooldown_until<=NEW.cooldown_until
       ) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker pending request requires matching durable receipt';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS meli_copy_worker_epoch_guard ON app.meli_copy_worker_epoch;
CREATE TRIGGER meli_copy_worker_epoch_guard
    BEFORE INSERT OR UPDATE OR DELETE ON app.meli_copy_worker_epoch
    FOR EACH ROW EXECUTE FUNCTION app.meli_copy_worker_epoch_guard();

DROP TRIGGER IF EXISTS meli_copy_worker_epoch_no_truncate ON app.meli_copy_worker_epoch;
CREATE TRIGGER meli_copy_worker_epoch_no_truncate
    BEFORE TRUNCATE ON app.meli_copy_worker_epoch
    FOR EACH STATEMENT EXECUTE FUNCTION app.meli_copy_worker_epoch_guard();

DO $$
BEGIN
    IF (SELECT count(*) FROM app.meli_copy_worker_epoch WHERE singleton) <> 1 THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy worker epoch row missing; manual investigation required';
    END IF;
END;
$$;

ALTER TABLE app.meli_copy_batches ADD COLUMN IF NOT EXISTS paused_at timestamptz;
ALTER TABLE app.meli_copy_batches ADD COLUMN IF NOT EXISTS control_version bigint NOT NULL DEFAULT 0;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app.meli_copy_batches'::regclass
                   AND conname='meli_copy_batches_control_shape') THEN
        ALTER TABLE app.meli_copy_batches ADD CONSTRAINT meli_copy_batches_control_shape
            CHECK (control_version >= 0 AND
                (paused_at IS NULL OR state IN ('resolving','copying')));
    END IF;
END;
$$;

-- Separate from the historical 0043 guard, so its CREATE OR REPLACE replay
-- cannot erase this control-field check. Runtime control CAS follows in B2.
CREATE OR REPLACE FUNCTION app.meli_copy_batch_control_guard()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, app
AS $$
BEGIN
    IF NEW.control_version < OLD.control_version
       OR NEW.control_version - OLD.control_version > 1
       OR (NEW.paused_at IS DISTINCT FROM OLD.paused_at AND NEW.control_version = OLD.control_version)
       OR (OLD.state IN ('completed','partial','needs_review','cancelled')
           AND ROW(NEW.paused_at,NEW.control_version) IS DISTINCT FROM ROW(OLD.paused_at,OLD.control_version)) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='invalid copy batch control transition';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS meli_copy_batches_control_guard ON app.meli_copy_batches;
CREATE TRIGGER meli_copy_batches_control_guard
    BEFORE UPDATE ON app.meli_copy_batches
    FOR EACH ROW EXECUTE FUNCTION app.meli_copy_batch_control_guard();
