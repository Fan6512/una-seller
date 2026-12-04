-- User-owned same-product groups. Members retain source snapshots if a source is deleted.
CREATE TABLE IF NOT EXISTS app.product_groups (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner_user_id uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
 name text NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
 purchase_info jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(purchase_info)='object'),
 default_purchase_cost_cny numeric(16,4) CHECK (default_purchase_cost_cny IS NULL OR (default_purchase_cost_cny>=0 AND default_purchase_cost_cny<1000000000000)),
 default_package jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(default_package)='object'),
 revision bigint NOT NULL DEFAULT 1 CHECK (revision>0),
 facts_version bigint NOT NULL DEFAULT 1 CHECK (facts_version>0),
 input_digest text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 CONSTRAINT product_groups_id_owner_unique UNIQUE(id,owner_user_id)
);
CREATE INDEX IF NOT EXISTS product_groups_owner_updated_idx ON app.product_groups(owner_user_id,updated_at DESC,id);
CREATE TABLE IF NOT EXISTS app.product_group_members (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 group_id uuid NOT NULL REFERENCES app.product_groups(id) ON DELETE CASCADE,
 owner_user_id uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
 source_product_id uuid REFERENCES app.source_products(id) ON DELETE SET NULL,
 source_title_snapshot text NOT NULL CHECK (char_length(source_title_snapshot)<=500),
 main_image_url_snapshot text CHECK (main_image_url_snapshot IS NULL OR char_length(main_image_url_snapshot)<=2048),
 lifecycle text NOT NULL DEFAULT 'active' CHECK (lifecycle IN ('active','transferred','removed','source_unavailable')),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 CONSTRAINT product_group_members_group_owner_fk FOREIGN KEY(group_id,owner_user_id) REFERENCES app.product_groups(id,owner_user_id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX IF NOT EXISTS product_group_members_source_unique ON app.product_group_members(group_id,source_product_id) WHERE source_product_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS product_group_members_owner_group_idx ON app.product_group_members(owner_user_id,group_id,created_at,id);
ALTER TABLE app.product_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.product_group_members ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.product_groups FROM PUBLIC;
REVOKE ALL ON app.product_group_members FROM PUBLIC;
COMMENT ON TABLE app.product_groups IS 'User-owned same-product organization groups; never merges or owns product records.';
COMMENT ON TABLE app.product_group_members IS 'Membership links with source title/image snapshots; source deletion preserves the member row.';

-- Preserve the group member row and its title/image snapshots when a source is deleted.
CREATE OR REPLACE FUNCTION app.mark_product_group_source_unavailable()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.source_product_id IS NOT NULL AND NEW.source_product_id IS NULL AND OLD.lifecycle <> 'removed' THEN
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
