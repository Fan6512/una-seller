-- A local draft owns its editable fields; retain one immutable source identity
-- per account/store/site/seller/listing without depending on a copy Worker.
ALTER TABLE app.own_products
    ADD COLUMN IF NOT EXISTS published_listing_source jsonb
    CHECK (published_listing_source IS NULL OR (
        jsonb_typeof(published_listing_source)='object'
        AND published_listing_source ?& ARRAY['store_id','site_id','logistic_type','merchant_id','seller_id','listing_id']
        AND COALESCE(published_listing_source->>'store_id','')<>''
        AND COALESCE(published_listing_source->>'site_id','')<>''
        AND COALESCE(published_listing_source->>'logistic_type','')<>''
        AND COALESCE(published_listing_source->>'merchant_id','')<>''
        AND COALESCE(published_listing_source->>'seller_id','')<>''
        AND COALESCE(published_listing_source->>'listing_id','')<>''
    ));
CREATE UNIQUE INDEX IF NOT EXISTS own_products_published_listing_source_idx
    ON app.own_products (owner_user_id,
        (published_listing_source->>'store_id'),
        (published_listing_source->>'site_id'),
        (published_listing_source->>'logistic_type'),
        (published_listing_source->>'merchant_id'),
        (published_listing_source->>'seller_id'),
        (published_listing_source->>'listing_id'))
    WHERE published_listing_source IS NOT NULL;
