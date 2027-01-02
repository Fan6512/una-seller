-- Additive evidence only; unknown historical rows remain NULL.
ALTER TABLE app.source_product_variants
 ADD COLUMN IF NOT EXISTS source_child_id text,
 ADD COLUMN IF NOT EXISTS source_child_id_provenance text;
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app.source_product_variants'::regclass AND conname='source_variant_child_identity') THEN
 ALTER TABLE app.source_product_variants ADD CONSTRAINT source_variant_child_identity CHECK (
  (source_child_id IS NULL AND source_child_id_provenance IS NULL) OR
  (source_child_id IS NOT NULL AND source_child_id_provenance IS NOT NULL AND source_child_id ~ '^[A-Z0-9]{10}$'
  AND source_child_id_provenance IN ('amazon_option_asin','amazon_option_url') AND (price IS NULL OR currency IS NOT NULL AND currency='USD'))
 );
 END IF;
END $$;
CREATE UNIQUE INDEX IF NOT EXISTS source_variant_child_unique_idx ON app.source_product_variants(source_product_id,source_child_id) WHERE source_child_id IS NOT NULL;
