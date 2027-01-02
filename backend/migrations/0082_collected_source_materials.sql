-- Only new collection promotions record a point-in-time source snapshot.
-- Old rows and independent copies stay NULL: edited descriptions cannot be trusted as source.
-- An empty snapshot still records that the source had no material at promotion.
ALTER TABLE app.own_products ADD COLUMN IF NOT EXISTS collected_source_materials jsonb
  CHECK (collected_source_materials IS NULL OR (
    jsonb_typeof(collected_source_materials) = 'object'
    AND collected_source_materials ? 'description'
    AND collected_source_materials ? 'bullet_points'
    AND jsonb_typeof(collected_source_materials->'description') IN ('null','string')
    AND CASE WHEN jsonb_typeof(collected_source_materials->'bullet_points') = 'array'
      THEN jsonb_array_length(collected_source_materials->'bullet_points') <= 50 ELSE false END
  ));
