-- Keep the legacy null-review path only while this exact owner's product
-- has never adopted managed images. A source URL cannot authorize a replacement.
CREATE OR REPLACE VIEW app.cbt_reviewed_publication_inputs WITH (security_invoker=true) AS
SELECT i.* FROM app.cbt_publication_inputs i
WHERE (i.image_review IS NULL
    AND EXISTS (SELECT FROM app.own_products p WHERE p.owner_user_id=i.owner_user_id AND p.id=i.own_product_id AND NOT p.collected_images_managed)
    AND NOT EXISTS (SELECT FROM app.meli_copy_tasks t WHERE t.owner_user_id=i.owner_user_id AND t.product_id=i.own_product_id))
 OR i.image_review = jsonb_build_array(i.owner_user_id,i.own_product_id,i.store_id,i.product_revision,
    i.site_id,i.parent_seller_id,i.site_seller_id,i.listing_type_id,i.pictures_by_variant,extract(epoch FROM i.approved_until));
REVOKE ALL ON app.cbt_reviewed_publication_inputs FROM PUBLIC;
