-- E1-C: keep the existing batch/group/task state machines; association is immutable.
ALTER TABLE app.meli_copy_batches ADD COLUMN IF NOT EXISTS parent_batch_id uuid;
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app.meli_copy_batches'::regclass AND conname='meli_copy_batch_parent_fk') THEN
        ALTER TABLE app.meli_copy_batches ADD CONSTRAINT meli_copy_batch_parent_fk
            FOREIGN KEY(owner_user_id,parent_batch_id)
            REFERENCES app.meli_copy_batches(owner_user_id,id) DEFERRABLE INITIALLY DEFERRED;
    END IF;
END;
$$;
CREATE UNIQUE INDEX IF NOT EXISTS meli_copy_batch_one_successor_idx
    ON app.meli_copy_batches(owner_user_id,parent_batch_id) WHERE parent_batch_id IS NOT NULL;
-- Active recovery reads this bounded-by-owner subset instead of scanning history.
CREATE INDEX IF NOT EXISTS meli_copy_batches_owner_active_idx
    ON app.meli_copy_batches(owner_user_id,created_at DESC,id) WHERE state IN ('resolving','copying');
CREATE OR REPLACE FUNCTION app.meli_copy_batch_parent_immutable()
RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,app AS $$
BEGIN
    IF TG_OP='UPDATE' AND NEW.parent_batch_id IS DISTINCT FROM OLD.parent_batch_id THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch parent is immutable';
    END IF;
    IF NEW.parent_batch_id=NEW.id THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch cannot reference itself';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS meli_copy_batch_parent_immutable ON app.meli_copy_batches;
CREATE TRIGGER meli_copy_batch_parent_immutable BEFORE INSERT OR UPDATE ON app.meli_copy_batches
    FOR EACH ROW EXECUTE FUNCTION app.meli_copy_batch_parent_immutable();

CREATE OR REPLACE FUNCTION app.meli_copy_batch_continuation_assert(p_owner uuid,p_batch uuid)
RETURNS void LANGUAGE plpgsql SET search_path=pg_catalog,app AS $$
DECLARE
    parent uuid;
    current_id uuid;
    prior uuid;
    st text;
    chain uuid[] := ARRAY[p_batch];
BEGIN
    SELECT parent_batch_id INTO parent FROM app.meli_copy_batches WHERE owner_user_id=p_owner AND id=p_batch;
    IF parent IS NULL THEN RETURN; END IF;
    current_id := parent;
    WHILE current_id IS NOT NULL LOOP
        IF current_id=ANY(chain) OR cardinality(chain)>=4 THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch continuation cycle or depth exceeded';
        END IF;
        SELECT parent_batch_id,state INTO prior,st FROM app.meli_copy_batches WHERE owner_user_id=p_owner AND id=current_id;
        IF NOT FOUND OR st NOT IN ('completed','partial','needs_review','cancelled') THEN
            RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch continuation requires terminal ancestors';
        END IF;
        chain := array_append(chain,current_id);
        current_id := prior;
    END LOOP;
    -- A successor is permitted only when every ancestor row has a proven
    -- terminal outcome. Missing/unknown siblings must not consume the one
    -- allowed successor, even when a direct DML writer supplies a valid row.
    IF EXISTS (
        SELECT 1 FROM app.meli_copy_batch_selections src
        LEFT JOIN app.meli_copy_batch_groups g
          ON g.owner_user_id=src.owner_user_id AND g.batch_id=src.batch_id AND g.id=src.group_id
        LEFT JOIN app.meli_copy_tasks t
          ON t.owner_user_id=src.owner_user_id AND t.batch_id=src.batch_id AND t.batch_group_id=src.group_id AND t.task_kind='batch_group_copy'
        LEFT JOIN app.meli_copy_batch_group_evidence e
          ON e.owner_user_id=g.owner_user_id AND e.batch_id=g.batch_id AND e.group_id=g.id
        WHERE src.owner_user_id=p_owner AND src.batch_id=ANY(chain[2:4])
          AND NOT COALESCE((
            src.evidence_version=1 AND src.identity_evidence IS NOT NULL AND src.evidence_digest IS NOT NULL
            AND g.evidence_digest IS NOT NULL
            AND COALESCE(g.planning_evidence_version,e.evidence_version)=1
            AND COALESCE(g.planning_identity_evidence,e.identity_evidence) IS NOT NULL
            AND (
                (src.state='grouped' AND g.state='completed' AND t.state='completed')
                OR (src.state='cancelled' AND src.reason_code='user_cancelled'
                    AND g.state='cancelled' AND t.state='cancelled' AND t.product_id IS NULL
                    AND app.meli_copy_batch_partition_is_active(p_owner,src.batch_id,src.merchant_id))
            )
          ),false)
    ) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch continuation has unproven ancestor rows';
    END IF;
    -- Membership is already checked below in the child-to-parent direction.
    -- The reverse cardinality check disallows omitting a safe cancelled row.
    IF (SELECT count(*) FROM app.meli_copy_batch_selections WHERE owner_user_id=p_owner AND batch_id=p_batch)
       <> (SELECT count(*) FROM app.meli_copy_batch_selections WHERE owner_user_id=p_owner AND batch_id=parent AND state='cancelled') THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch continuation must cover all cancelled parent rows';
    END IF;
    IF EXISTS (
        SELECT 1 FROM app.meli_copy_tasks t WHERE t.owner_user_id=p_owner AND t.batch_id=ANY(chain[2:4])
        AND (t.state IN ('queued','running','retry_wait') OR t.settlement_reason IS NOT NULL OR t.lease_token IS NOT NULL)
    ) OR EXISTS (
        SELECT 1 FROM app.meli_copy_batch_selections child
        WHERE child.owner_user_id=p_owner AND child.batch_id=p_batch
        AND (NOT EXISTS (
            SELECT 1 FROM app.meli_copy_batch_selections src
            LEFT JOIN app.meli_copy_batch_groups g ON g.owner_user_id=src.owner_user_id AND g.batch_id=src.batch_id AND g.id=src.group_id
            LEFT JOIN app.meli_copy_tasks t ON t.owner_user_id=src.owner_user_id AND t.batch_id=src.batch_id AND t.batch_group_id=src.group_id AND t.task_kind='batch_group_copy'
            WHERE src.owner_user_id=p_owner AND src.batch_id=parent AND src.store_id=child.store_id AND src.site_id=child.site_id
              AND src.logistic_type=child.logistic_type AND src.item_id=child.item_id AND src.state='cancelled'
              AND src.reason_code='user_cancelled' AND src.merchant_id=child.merchant_id
              AND src.evidence_version=1 AND src.identity_evidence IS NOT NULL
              AND g.state='cancelled' AND t.state='cancelled' AND t.product_id IS NULL
              AND EXISTS (SELECT 1 FROM app.meli_copy_batches b CROSS JOIN LATERAL jsonb_array_elements(b.sealed_merchant_partitions->'partitions') part
                 WHERE b.owner_user_id=p_owner AND b.id=parent AND part->>'merchant_id'=src.merchant_id AND part->>'authorization_state'='active')
        ) OR EXISTS (
            SELECT 1 FROM app.meli_copy_batch_selections src JOIN app.meli_copy_batch_groups g
            ON g.owner_user_id=src.owner_user_id AND g.batch_id=src.batch_id AND g.id=src.group_id
            WHERE src.owner_user_id=p_owner AND src.batch_id=ANY(chain[2:4]) AND g.state='completed'
            AND src.store_id=child.store_id AND src.site_id=child.site_id AND src.logistic_type=child.logistic_type AND src.item_id=child.item_id
        ))
    ) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='copy batch continuation contains unproven or covered selections';
    END IF;
END;
$$;

-- 0043 reinstalls its original assertion on every full replay. Restore the
-- complete original assertion with only the continuation/count extension.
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
    v_partitions jsonb;
BEGIN
    SELECT state, finished_at, cancelled_at, sealed_merchant_partitions
      INTO v_state, v_finished_at, v_cancelled_at, v_partitions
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
    IF v_selection_count < (CASE WHEN EXISTS(SELECT 1 FROM app.meli_copy_batches WHERE owner_user_id=p_owner AND id=p_batch AND parent_batch_id IS NOT NULL) THEN 1 ELSE 2 END) OR v_selection_count > 100 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_selection_count',
            MESSAGE='copy batch selection count outside root or continuation bounds';
    END IF;

    PERFORM app.meli_copy_batch_continuation_assert(p_owner,p_batch);

    SELECT count(*) INTO v_completed_groups
      FROM app.meli_copy_batch_groups
     WHERE owner_user_id=p_owner AND batch_id=p_batch AND state='completed';

    SELECT count(*) INTO v_active_tasks
      FROM app.meli_copy_tasks
     WHERE owner_user_id=p_owner AND batch_id=p_batch
       AND state IN ('queued','running','retry_wait');

    -- Expand the bounded ordinal list once. Compare both directions with
    -- the same scoped selection set instead of re-expanding JSON per row.
    IF EXISTS (
        WITH partitions AS MATERIALIZED (
            SELECT p->>'merchant_id' AS merchant, p->>'authorization_state' AS auth_state,
                   p->'ordinals' AS ordinals
              FROM jsonb_array_elements(v_partitions->'partitions') p
        ), members AS MATERIALIZED (
            SELECT p.merchant, p.auth_state, (o #>> '{}')::integer AS ordinal
              FROM partitions p CROSS JOIN LATERAL jsonb_array_elements(p.ordinals) o
        ), selections AS MATERIALIZED (
            SELECT ordinal, merchant_id, state, group_id
              FROM app.meli_copy_batch_selections
             WHERE owner_user_id=p_owner AND batch_id=p_batch
        )
        SELECT 1 FROM members m LEFT JOIN selections s ON s.ordinal=m.ordinal
         WHERE s.ordinal IS NULL OR s.merchant_id IS DISTINCT FROM m.merchant
            OR s.state NOT IN ('grouped','needs_review','rejected','cancelled')
            OR (m.auth_state='active' AND s.state='needs_review' AND s.group_id IS NULL)
        UNION ALL
        SELECT 1 FROM selections s JOIN partitions p ON p.merchant=s.merchant_id
          LEFT JOIN members m ON m.merchant=s.merchant_id AND m.ordinal=s.ordinal
         WHERE m.ordinal IS NULL
    ) THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_partition_selection_membership',
            MESSAGE='sealed partition must cover exactly its merchant selections with determined outcomes';
    END IF;

    IF jsonb_array_length(v_partitions->'partitions')>0 AND EXISTS (
        SELECT 1 FROM app.meli_copy_batch_selections s
         WHERE s.owner_user_id=p_owner AND s.batch_id=p_batch
           AND s.merchant_id IS NULL AND s.state IN ('pending_identity','unresolved','needs_review')
    ) THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_no_unresolved_global_wildcard',
            MESSAGE='unknown-merchant unresolved selection is a global wildcard and blocks partition release';
    END IF;

    -- Group identity outcomes and partition authorization are distinct.
    -- A proven blocked group has no child; unresolved wildcards above still
    -- prevent release, and a blocked partition below has no released group.
    IF EXISTS (
        SELECT 1
          FROM jsonb_array_elements(v_partitions->'partitions') p
          JOIN app.meli_copy_batch_groups g
            ON g.owner_user_id=p_owner AND g.batch_id=p_batch AND g.merchant_id=p->>'merchant_id'
         WHERE p->>'authorization_state'='blocked' AND g.state='released'
    ) THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_blocked_partition_no_released_group',
            MESSAGE='blocked merchant partition cannot retain a released group or active child';
    END IF;

    IF v_state IN ('resolving','copying') AND v_active_tasks=0 THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='active copy batch must retain an active coordinator or child task';
    END IF;

    IF v_state IN ('completed','partial','needs_review','cancelled') AND v_active_tasks <> 0 THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='meli_copy_batch_no_active_terminal_tasks',
            MESSAGE='terminal copy batch cannot retain active coordinator or child tasks';
    END IF;

    IF v_state IN ('completed','partial','needs_review','cancelled') AND EXISTS (
        SELECT 1 FROM app.meli_copy_batch_selections
         WHERE owner_user_id=p_owner AND batch_id=p_batch AND state IN ('pending_identity','resolved')
    ) THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='terminal batch cannot retain pending or unmaterialized resolved selections';
    END IF;
    IF v_state='needs_review' AND v_cancelled_at IS NOT NULL THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='cancelled batch without successful groups must be cancelled, not needs_review';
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
    IF v_state='completed' AND v_coordinator_state IS DISTINCT FROM 'resolved' THEN
        RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='completed batch requires a resolved coordinator';
    END IF;
END;
$$;

DO $$
DECLARE row record;
BEGIN
    FOR row IN SELECT owner_user_id,id FROM app.meli_copy_batches WHERE parent_batch_id IS NOT NULL LOOP
        PERFORM app.meli_copy_batch_assert(row.owner_user_id,row.id);
    END LOOP;
END;
$$;
