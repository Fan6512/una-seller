BEGIN;

-- Abort on lock contention rather than queueing all live catalog readers.
SET LOCAL lock_timeout = '5s';

-- An old skipped row has no known reason. New rejected snapshots carry
-- only a fixed code, never platform text or identifiers.
ALTER TABLE app.meli_listing_task_items ADD COLUMN IF NOT EXISTS error_code text NOT NULL DEFAULT ''
    CHECK (error_code='' OR (error_code='snapshot_rejected' AND state='skipped'));

-- Missing seller evidence stays archived under an empty key.
ALTER TABLE app.meli_published_listings ADD COLUMN IF NOT EXISTS seller_id text
    GENERATED ALWAYS AS (COALESCE(details->>'seller_id','')) STORED;
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid='app.meli_published_listings'::regclass
                   AND conname='meli_published_listings_binding_pk') THEN
        ALTER TABLE app.meli_published_listings DROP CONSTRAINT meli_published_listings_pkey,
            ADD CONSTRAINT meli_published_listings_binding_pk
            PRIMARY KEY (store_id,site_id,logistic_type,seller_id,listing_id);
        ALTER TABLE app.meli_listing_syncs DROP CONSTRAINT meli_listing_syncs_pkey,
            ADD PRIMARY KEY (store_id,site_id,logistic_type,seller_id);
        ALTER TABLE app.meli_listing_tasks DROP CONSTRAINT meli_listing_tasks_store_id_site_id_logistic_type_key,
            ADD UNIQUE (store_id,site_id,logistic_type,seller_id);
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS app.meli_listing_variant_archive (
    store_id uuid NOT NULL REFERENCES app.meli_store_connections(id) ON DELETE RESTRICT,
    site_id text NOT NULL,
    logistic_type text NOT NULL,
    seller_id text NOT NULL,
    listing_id text NOT NULL,
    details jsonb NOT NULL,
    checked_at timestamptz,
    detail_unavailable_at timestamptz,
    archived_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS meli_listing_variant_archive_store_idx ON app.meli_listing_variant_archive(store_id);
ALTER TABLE app.meli_listing_variant_archive ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.meli_listing_variant_archive FROM PUBLIC;

CREATE OR REPLACE FUNCTION app.archive_reassigned_listing_variant() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
DECLARE
    identity_key text;
    reassigned boolean := false;
    missing_identity boolean := false;
BEGIN
    FOREACH identity_key IN ARRAY ARRAY['user_product_id','siteless_user_product_id'] LOOP
        IF NULLIF(OLD.details->>identity_key,'') IS NULL THEN
            CONTINUE;
        END IF;
        IF NULLIF(NEW.details->>identity_key,'') IS NULL THEN
            missing_identity := true;
        ELSIF OLD.details->>identity_key <> NEW.details->>identity_key THEN
            reassigned := true;
        END IF;
    END LOOP;
    IF reassigned OR missing_identity THEN
        -- Ambiguous snapshots cannot replace a known association. A proven
        -- reassignment preserves the previous snapshot before becoming current.
        IF missing_identity OR NEW.details->>'partial' IS DISTINCT FROM 'false' THEN
            RETURN NULL;
        END IF;
        IF NOT COALESCE(pg_input_is_valid(NEW.details->>'last_updated','timestamptz'),false)
            OR NOT COALESCE(pg_input_is_valid(OLD.details->>'last_updated','timestamptz'),false) THEN
            RETURN NULL;
        END IF;
        IF (NEW.details->>'last_updated')::timestamptz <= (OLD.details->>'last_updated')::timestamptz THEN
            RETURN NULL;
        END IF;
        INSERT INTO app.meli_listing_variant_archive
            (store_id,site_id,logistic_type,seller_id,listing_id,details,checked_at,detail_unavailable_at)
        VALUES (OLD.store_id,OLD.site_id,OLD.logistic_type,OLD.seller_id,OLD.listing_id,
                OLD.details,OLD.checked_at,OLD.detail_unavailable_at);
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS meli_listing_variant_archive ON app.meli_published_listings;
CREATE TRIGGER meli_listing_variant_archive BEFORE UPDATE OF details ON app.meli_published_listings
    FOR EACH ROW EXECUTE FUNCTION app.archive_reassigned_listing_variant();

COMMIT;
