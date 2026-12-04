-- User-owned same-product groups. Candidate progress is stored in the group row;
-- members preserve the minimum source snapshot when a source is deleted.
CREATE TABLE IF NOT EXISTS app.product_groups (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
    procurement_raw_text text NOT NULL DEFAULT '' CHECK (char_length(procurement_raw_text) <= 20000),
    procurement_confirmed_facts jsonb NOT NULL DEFAULT '{}'::jsonb
        CHECK (jsonb_typeof(procurement_confirmed_facts) = 'object'),
    package_weight_g numeric(12,3)
        CHECK (package_weight_g IS NULL OR package_weight_g >= 0),
    package_length_cm numeric(12,3)
        CHECK (package_length_cm IS NULL OR package_length_cm >= 0),
    package_width_cm numeric(12,3)
        CHECK (package_width_cm IS NULL OR package_width_cm >= 0),
    package_height_cm numeric(12,3)
        CHECK (package_height_cm IS NULL OR package_height_cm >= 0),
    purchase_cost_cny numeric(16,4)
        CHECK (purchase_cost_cny IS NULL OR (purchase_cost_cny >= 0 AND purchase_cost_cny < 1000000000000)),
    facts_version bigint NOT NULL DEFAULT 1 CHECK (facts_version > 0),
    candidates jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(candidates) = 'object'),
    input_digest text NOT NULL DEFAULT '',
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT product_groups_id_owner_unique UNIQUE (id, owner_user_id)
);
CREATE INDEX IF NOT EXISTS product_groups_owner_updated_idx
    ON app.product_groups(owner_user_id, updated_at DESC, id);
ALTER TABLE app.product_groups ADD COLUMN IF NOT EXISTS input_digest text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS app.product_group_members (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    group_id uuid NOT NULL REFERENCES app.product_groups(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
    source_product_id uuid REFERENCES app.source_products(id) ON DELETE SET NULL,
    working_draft_source_product_id uuid
        REFERENCES app.collection_working_drafts(source_product_id) ON DELETE SET NULL,
    source_title_snapshot text NOT NULL CHECK (char_length(source_title_snapshot) <= 500),
    main_image_url_snapshot text
        CHECK (main_image_url_snapshot IS NULL OR char_length(main_image_url_snapshot) <= 2048),
    lifecycle text NOT NULL DEFAULT 'active'
        CHECK (lifecycle IN ('active', 'transferred', 'removed', 'source_unavailable')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT product_group_members_group_owner_fk
        FOREIGN KEY (group_id, owner_user_id)
        REFERENCES app.product_groups(id, owner_user_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS product_group_members_owner_group_idx
    ON app.product_group_members(owner_user_id, group_id, created_at, id);
-- Include historical rows too: both foreign keys must be cheap to SET NULL on
-- source / working-draft deletion, not only for currently effective members.
CREATE INDEX IF NOT EXISTS product_group_members_source_fk_idx
    ON app.product_group_members(source_product_id) WHERE source_product_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS product_group_members_working_draft_fk_idx
    ON app.product_group_members(working_draft_source_product_id)
    WHERE working_draft_source_product_id IS NOT NULL;

-- Only active collection sources occupy a live group. Transferred members are
-- historical links and no longer reserve the source; OwnProduct prevents them
-- from being added again while the product remains in the product box.
-- api migrate re-applies embedded SQL on every invocation. Replace the index only
-- when an older definition is present; do not rebuild a correct index (and take
-- an unnecessary table lock) on every later migration run.
DO $wb04$
DECLARE
    existing_predicate text;
BEGIN
    SELECT pg_get_expr(indpred, indrelid)
    INTO existing_predicate
    FROM pg_index
    WHERE indexrelid = to_regclass('app.product_group_members_source_active_unique');

    IF to_regclass('app.product_group_members_source_active_unique') IS NOT NULL
       AND (
           existing_predicate IS NULL
           OR existing_predicate NOT LIKE '%lifecycle = ''active''%'
           OR existing_predicate LIKE '%transferred%'
       ) THEN
        DROP INDEX app.product_group_members_source_active_unique;
    END IF;
END;
$wb04$;
DROP INDEX IF EXISTS app.product_group_members_source_unique;
CREATE UNIQUE INDEX IF NOT EXISTS product_group_members_source_active_unique
    ON app.product_group_members(source_product_id)
    WHERE source_product_id IS NOT NULL AND lifecycle='active';

ALTER TABLE app.product_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.product_group_members ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.product_groups FROM PUBLIC;
REVOKE ALL ON app.product_group_members FROM PUBLIC;

COMMENT ON TABLE app.product_groups IS
    'User-owned same-product groups; procurement/package facts and candidate progress live on the group.';
COMMENT ON TABLE app.product_group_members IS
    'One active group per source; transferred rows are history; source deletion preserves title/image snapshots and independent products.';

-- The FK action keeps the member row and its snapshot; this trigger records the
-- lifecycle transition. Removed members remain removed if their source is later deleted.
CREATE OR REPLACE FUNCTION app.mark_product_group_source_unavailable()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    -- Only a source still in the collection workspace becomes unavailable.
    -- A transferred member remains transferred history when its source row is deleted.
    IF OLD.source_product_id IS NOT NULL
       AND NEW.source_product_id IS NULL
       AND OLD.lifecycle = 'active' THEN
        NEW.lifecycle := 'source_unavailable';
        NEW.updated_at := now();
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS product_group_source_unavailable_trigger ON app.product_group_members;
CREATE TRIGGER product_group_source_unavailable_trigger
BEFORE UPDATE OF source_product_id ON app.product_group_members
FOR EACH ROW
EXECUTE FUNCTION app.mark_product_group_source_unavailable();

-- Source loss changes the effective member set. Bump both the CAS revision and
-- facts version so previously persisted candidates can be marked stale.
CREATE OR REPLACE FUNCTION app.bump_product_group_source_facts()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.source_product_id IS NOT NULL
       AND NEW.source_product_id IS NULL
       AND OLD.lifecycle = 'active' THEN
        UPDATE app.product_groups
        SET revision = revision + 1,
            facts_version = facts_version + 1,
            input_digest = '',
            updated_at = now()
        WHERE id = NEW.group_id AND owner_user_id = NEW.owner_user_id;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS product_group_source_facts_trigger ON app.product_group_members;
CREATE TRIGGER product_group_source_facts_trigger
AFTER UPDATE OF source_product_id ON app.product_group_members
FOR EACH ROW
EXECUTE FUNCTION app.bump_product_group_source_facts();

-- Source text is part of the group candidate input. Invalidate the stored
-- digest and bump both versions whenever an effective member's source changes.
CREATE OR REPLACE FUNCTION app.bump_product_group_source_content()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF (OLD.title, OLD.description, OLD.bullet_points)
       IS DISTINCT FROM (NEW.title, NEW.description, NEW.bullet_points) THEN
        UPDATE app.product_groups g
        SET revision = revision + 1,
            facts_version = facts_version + 1,
            input_digest = '',
            updated_at = now()
        FROM app.product_group_members m
        WHERE m.group_id = g.id
          AND m.owner_user_id = g.owner_user_id
          AND m.source_product_id = NEW.id
          AND m.lifecycle='active';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS product_group_source_content_trigger ON app.source_products;
CREATE TRIGGER product_group_source_content_trigger
AFTER UPDATE OF title, description, bullet_points ON app.source_products
FOR EACH ROW
EXECUTE FUNCTION app.bump_product_group_source_content();
-- Any active AI-input membership change outside the Store API must invalidate
-- the digest too. Promotion (active -> transferred) removes the source from
-- the input set and therefore deliberately invalidates it.
CREATE OR REPLACE FUNCTION app.invalidate_product_group_member_inputs()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    old_effective boolean;
    new_effective boolean;
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.source_product_id IS NOT NULL
           AND NEW.lifecycle = 'active' THEN
            UPDATE app.product_groups
            SET input_digest = '', updated_at = now()
            WHERE id = NEW.group_id AND owner_user_id = NEW.owner_user_id;
        END IF;
        RETURN NEW;
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.source_product_id IS NOT NULL
           AND OLD.lifecycle = 'active' THEN
            UPDATE app.product_groups
            SET input_digest = '', updated_at = now()
            WHERE id = OLD.group_id AND owner_user_id = OLD.owner_user_id;
        END IF;
        RETURN OLD;
    END IF;

    old_effective := OLD.source_product_id IS NOT NULL
        AND OLD.lifecycle = 'active';
    new_effective := NEW.source_product_id IS NOT NULL
        AND NEW.lifecycle = 'active';

    IF old_effective AND (
        NOT new_effective
        OR OLD.group_id IS DISTINCT FROM NEW.group_id
        OR OLD.source_product_id IS DISTINCT FROM NEW.source_product_id
    ) THEN
        UPDATE app.product_groups
        SET input_digest = '', updated_at = now()
        WHERE id = OLD.group_id AND owner_user_id = OLD.owner_user_id;
    END IF;
    IF new_effective AND (
        NOT old_effective
        OR OLD.group_id IS DISTINCT FROM NEW.group_id
        OR OLD.source_product_id IS DISTINCT FROM NEW.source_product_id
    ) THEN
        UPDATE app.product_groups
        SET input_digest = '', updated_at = now()
        WHERE id = NEW.group_id AND owner_user_id = NEW.owner_user_id;
    END IF;

    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS product_group_member_inputs_trigger ON app.product_group_members;
CREATE TRIGGER product_group_member_inputs_trigger
AFTER INSERT OR DELETE OR UPDATE OF group_id, source_product_id, lifecycle
ON app.product_group_members
FOR EACH ROW
EXECUTE FUNCTION app.invalidate_product_group_member_inputs();

-- Group-owned procurement/package facts are part of the digest as well.
-- Store.UpdateProductGroup recomputes it before commit; direct SQL writes leave
-- an empty digest so any future candidate consumer must fail closed.
CREATE OR REPLACE FUNCTION app.invalidate_product_group_owned_inputs()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF (OLD.name, OLD.procurement_raw_text, OLD.procurement_confirmed_facts,
        OLD.package_weight_g, OLD.package_length_cm, OLD.package_width_cm,
        OLD.package_height_cm, OLD.purchase_cost_cny)
       IS DISTINCT FROM
       (NEW.name, NEW.procurement_raw_text, NEW.procurement_confirmed_facts,
        NEW.package_weight_g, NEW.package_length_cm, NEW.package_width_cm,
        NEW.package_height_cm, NEW.purchase_cost_cny) THEN
        UPDATE app.product_groups
        SET input_digest = '', updated_at = now()
        WHERE id = NEW.id AND owner_user_id = NEW.owner_user_id;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS product_group_owned_inputs_trigger ON app.product_groups;
CREATE TRIGGER product_group_owned_inputs_trigger
AFTER UPDATE OF name, procurement_raw_text, procurement_confirmed_facts,
    package_weight_g, package_length_cm, package_width_cm, package_height_cm,
    purchase_cost_cny
ON app.product_groups
FOR EACH ROW
EXECUTE FUNCTION app.invalidate_product_group_owned_inputs();
