-- One root still reserves the product/store. Siblings share the exact create body.
BEGIN;
ALTER TABLE app.cbt_publication_attempts
 ADD COLUMN IF NOT EXISTS primary_request uuid,
 ADD COLUMN IF NOT EXISTS site_errors jsonb NOT NULL DEFAULT '{}'::jsonb,
 ADD COLUMN IF NOT EXISTS retry_version integer NOT NULL DEFAULT 0;
DO $$
BEGIN
 IF NOT EXISTS (SELECT FROM pg_constraint WHERE conname='cbt_publication_batch_parent'
     AND conrelid='app.cbt_publication_attempts'::regclass) THEN
    ALTER TABLE app.cbt_publication_attempts ADD CONSTRAINT cbt_publication_batch_parent
        FOREIGN KEY (primary_request,store_id) REFERENCES app.cbt_publication_attempts(request_id,store_id);
    DROP INDEX app.cbt_publication_active_product_store;
    CREATE UNIQUE INDEX cbt_publication_active_product_store
        ON app.cbt_publication_attempts(owner_user_id, own_product_id, store_id)
        WHERE released_at IS NULL AND primary_request IS NULL;
    CREATE UNIQUE INDEX cbt_publication_active_site
        ON app.cbt_publication_attempts(owner_user_id, own_product_id, store_id, site_id)
        WHERE released_at IS NULL;
    -- One global UP legitimately maps to several destination identities.
    DROP INDEX app.cbt_pub_siteless_up;
    CREATE UNIQUE INDEX cbt_pub_siteless_up ON app.cbt_publication_identities
        (store_id, (verified_listing->>'SitelessUPID'), (verified_listing->'Scope'->>'Site'))
        WHERE verified_listing IS NOT NULL;
 END IF;
END;
$$;
COMMIT;
