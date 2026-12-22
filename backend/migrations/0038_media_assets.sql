-- IMG-01A/B: private, immutable original assets and product image slots.
-- Only verified stored objects may acquire a media_assets row.
CREATE TABLE IF NOT EXISTS app.media_assets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    storage_profile text NOT NULL CHECK (storage_profile ~ '^[a-zA-Z0-9_-]{1,64}$'),
    object_key text NOT NULL,
    byte_size bigint NOT NULL CHECK (byte_size BETWEEN 1 AND 16777216),
    content_type text NOT NULL CHECK (content_type IN ('image/jpeg','image/png')),
    width integer NOT NULL CHECK (width BETWEEN 1 AND 8192),
    height integer NOT NULL CHECK (height BETWEEN 1 AND 8192),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, owner_user_id),
    UNIQUE (owner_user_id, sha256, storage_profile),
    UNIQUE (storage_profile, object_key),
    CONSTRAINT media_assets_pixel_budget_check CHECK (width::bigint*height <= 16000000),
    CONSTRAINT media_assets_object_key_check CHECK (object_key='originals/'||owner_user_id::text||'/'||sha256)
);
ALTER TABLE app.media_assets ENABLE ROW LEVEL SECURITY;
CREATE OR REPLACE FUNCTION app.media_original_immutable() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
    IF TG_OP = 'DELETE' OR TG_OP = 'TRUNCATE' THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='media_original_immutable',
            MESSAGE='media original deletion is not supported';
    END IF;
    IF NEW IS DISTINCT FROM OLD THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='media_original_immutable',
            MESSAGE='media original is immutable';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS media_original_immutable ON app.media_assets;
CREATE TRIGGER media_original_immutable BEFORE UPDATE OR DELETE ON app.media_assets
FOR EACH ROW EXECUTE FUNCTION app.media_original_immutable();
DROP TRIGGER IF EXISTS media_original_no_truncate ON app.media_assets;
CREATE TRIGGER media_original_no_truncate BEFORE TRUNCATE ON app.media_assets
FOR EACH STATEMENT EXECUTE FUNCTION app.media_original_immutable();

-- A pending source URL is provenance, not permission to fetch arbitrary URLs.
-- Position 0 is the main image within each product or SKU group.
CREATE TABLE IF NOT EXISTS app.media_refs (
    owner_user_id uuid NOT NULL,
    own_product_id uuid NOT NULL,
    variant_key text NOT NULL DEFAULT '' CHECK (variant_key='' OR variant_key ~ '^[0-9a-f]{32}$'),
    position integer NOT NULL CHECK (position BETWEEN 0 AND 59),
    source_url text CHECK (length(source_url)<=4096 AND source_url LIKE 'https://%'),
    asset_id uuid,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','ready','failed')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_user_id, own_product_id, variant_key, position),
    FOREIGN KEY (own_product_id, owner_user_id) REFERENCES app.own_products(id, owner_user_id) ON DELETE CASCADE,
    FOREIGN KEY (asset_id, owner_user_id) REFERENCES app.media_assets(id, owner_user_id),
    CONSTRAINT media_refs_ready_asset_check CHECK ((state='ready') = (asset_id IS NOT NULL)),
    CONSTRAINT media_refs_pending_source_check CHECK (state='ready' OR source_url IS NOT NULL),
    CONSTRAINT media_refs_variant_position_check CHECK (variant_key='' OR position<30)
);
CREATE INDEX IF NOT EXISTS media_refs_asset_idx ON app.media_refs(asset_id, owner_user_id) WHERE asset_id IS NOT NULL;
ALTER TABLE app.media_refs ENABLE ROW LEVEL SECURITY;
-- Private app schema; no public policies or grants.
