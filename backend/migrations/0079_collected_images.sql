-- Opt-in is permanent even when the operator removes the last slot.
ALTER TABLE app.own_products ADD COLUMN IF NOT EXISTS collected_images_managed boolean NOT NULL DEFAULT false;

-- SKU deletion detaches only the removed slots, never original assets.
CREATE OR REPLACE FUNCTION app.collected_image_cleanup() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
    DELETE FROM app.media_refs r WHERE r.owner_user_id=NEW.owner_user_id AND r.own_product_id=NEW.id AND r.variant_key<>''
      AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(NEW.listing_fields->'variants')='array' THEN NEW.listing_fields->'variants' ELSE '[]'::jsonb END) v
                      WHERE v->>'variant_id'=r.variant_key);
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS collected_image_cleanup ON app.own_products;
CREATE TRIGGER collected_image_cleanup AFTER UPDATE OF listing_fields ON app.own_products
FOR EACH ROW WHEN (NEW.collected_images_managed) EXECUTE FUNCTION app.collected_image_cleanup();
