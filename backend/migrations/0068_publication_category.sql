BEGIN;
ALTER TABLE app.cbt_publication_skips ADD COLUMN IF NOT EXISTS prohibited_category text
 CHECK (prohibited_category ~ '^CBT[0-9]+$');
-- A corrected destination has its own create request, never a child of the old UP.
-- Keep the active-site index and the original root fence for all ordinary creates.
DO $$
BEGIN
 IF NOT EXISTS (SELECT FROM pg_attribute WHERE attrelid='app.cbt_publication_attempts'::regclass
                AND attname='category_retry_of' AND NOT attisdropped) THEN
    ALTER TABLE app.cbt_publication_attempts ADD COLUMN category_retry_of uuid
      REFERENCES app.cbt_publication_skips(request_id);
    DROP INDEX app.cbt_publication_active_product_store;
    CREATE UNIQUE INDEX cbt_publication_active_product_store
      ON app.cbt_publication_attempts(owner_user_id,own_product_id,store_id)
      WHERE released_at IS NULL AND primary_request IS NULL AND category_retry_of IS NULL;
    CREATE UNIQUE INDEX cbt_publication_category_retry
      ON app.cbt_publication_attempts(category_retry_of)
      WHERE released_at IS NULL AND category_retry_of IS NOT NULL;
 END IF;
END;
$$;
COMMIT;
