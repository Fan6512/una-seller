-- WB-06C: current image slots, not the immutable import plan, own readiness.
-- Existing unresolved coordinates are materialized exactly once, never revived
-- by repeated Apply after a user deletes/replaces a slot.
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

INSERT INTO app.media_refs(owner_user_id,own_product_id,variant_key,position,state,copy_error_code)
SELECT t.owner_user_id,t.product_id,x."VariantID",x."Position",'failed','source_missing'
FROM app.meli_copy_tasks t
CROSS JOIN LATERAL jsonb_to_recordset(t.image_plan) AS x("VariantID" text,"Position" integer,"URL" text)
JOIN app.own_products p ON p.id=t.product_id AND p.owner_user_id=t.owner_user_id
WHERE t.state='completed' AND NOT t.copy_slots_initialized AND x."URL"=''
AND (x."VariantID"='' OR EXISTS (SELECT 1 FROM jsonb_array_elements(
    CASE WHEN jsonb_typeof(p.listing_fields->'variants')='array' THEN p.listing_fields->'variants' ELSE '[]'::jsonb END
) v WHERE v->>'variant_id'=x."VariantID"))
ON CONFLICT DO NOTHING;
-- Only completed tasks with a product have a historical image plan.
-- Keep queued/running/retry tasks uninitialized. New completion marks the
-- flag atomically with all refs; an old writer cannot claim initialization.
UPDATE app.meli_copy_tasks SET copy_slots_initialized=true
WHERE state='completed' AND product_id IS NOT NULL AND NOT copy_slots_initialized;
ALTER TABLE app.meli_copy_tasks ALTER COLUMN copy_slots_initialized SET DEFAULT false;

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
