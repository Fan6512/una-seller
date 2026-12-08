-- WB-06C: current image slots, not the immutable import plan, own readiness.
-- New tasks start uninitialized and become initialized atomically with their
-- first complete set of media_refs. No legacy task backfill is performed.
ALTER TABLE app.meli_copy_tasks
    ADD COLUMN IF NOT EXISTS copy_slots_initialized boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS copy_reviewed_revision bigint NOT NULL DEFAULT 0 CHECK (copy_reviewed_revision>=0);

-- Distinct constraint identity is the durable one-time DDL marker.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.media_refs'::regclass AND conname='media_refs_source_state_v2_check') THEN
        ALTER TABLE app.media_refs DROP CONSTRAINT IF EXISTS media_refs_pending_source_check;
        ALTER TABLE app.media_refs ADD CONSTRAINT media_refs_source_state_v2_check CHECK (
            state='ready' OR source_url IS NOT NULL OR (state='failed' AND copy_error_code='source_missing'));
    ELSIF EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid='app.media_refs'::regclass AND conname='media_refs_source_state_v2_check' AND NOT convalidated) THEN
        ALTER TABLE app.media_refs VALIDATE CONSTRAINT media_refs_source_state_v2_check;
    END IF;
END;
$$;

-- There are no pre-existing copy tasks in the initial deployment. Do not
-- synthesize or backfill historical image slots; new copy completion writes
-- every ref and copy_slots_initialized=true in one transaction.

-- Copied products use current media_refs exclusively. The generic product
-- editor may change fields and SKU membership, but cannot smuggle raw image
-- URLs into the legacy projection or leave removed SKU jobs alive.
CREATE OR REPLACE FUNCTION app.copy_product_image_edit_guard() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM app.meli_copy_tasks t WHERE t.product_id=NEW.id AND t.owner_user_id=NEW.owner_user_id AND t.state='completed') THEN
        RETURN NEW;
    END IF;
    IF COALESCE(jsonb_array_length(CASE WHEN jsonb_typeof(NEW.listing_fields->'images')='array' THEN NEW.listing_fields->'images' ELSE '[]'::jsonb END),0)>0
       OR EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(NEW.listing_fields->'variants')='array' THEN NEW.listing_fields->'variants' ELSE '[]'::jsonb END) v
          WHERE jsonb_array_length(CASE WHEN jsonb_typeof(v->'image_urls')='array' THEN v->'image_urls' ELSE '[]'::jsonb END)>0) THEN
        RAISE EXCEPTION USING ERRCODE='23514', CONSTRAINT='copy_product_managed_images', MESSAGE='copied product images require the managed slot editor';
    END IF;
    DELETE FROM app.media_refs r WHERE r.owner_user_id=NEW.owner_user_id AND r.own_product_id=NEW.id AND r.variant_key<>''
      AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(NEW.listing_fields->'variants')='array' THEN NEW.listing_fields->'variants' ELSE '[]'::jsonb END) v
                      WHERE v->>'variant_id'=r.variant_key);
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS copy_product_image_edit_guard ON app.own_products;
CREATE TRIGGER copy_product_image_edit_guard AFTER UPDATE OF listing_fields ON app.own_products
FOR EACH ROW EXECUTE FUNCTION app.copy_product_image_edit_guard();
