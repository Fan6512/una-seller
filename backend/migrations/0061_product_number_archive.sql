-- Apply with the migration runner only. Every creator, including old clients,
-- goes through the same allocator. Gaps after rollbacks are intentional.
CREATE SEQUENCE IF NOT EXISTS app.own_product_number_seq AS bigint
    MINVALUE 100001 START WITH 100001 NO CYCLE;
ALTER TABLE app.own_products ADD COLUMN IF NOT EXISTS product_number bigint,
    ADD COLUMN IF NOT EXISTS archived_at timestamptz;
ALTER SEQUENCE app.own_product_number_seq OWNED BY app.own_products.product_number;

-- ALTER TABLE above holds an exclusive lock until this migration commits.
-- Sorting ROW_NUMBER (rather than relying on UPDATE execution order)
-- guarantees deterministic allocation for historical products.
DO $$
DECLARE hi bigint;
BEGIN
    IF EXISTS (SELECT FROM app.own_products WHERE product_number IS NULL) THEN
        IF EXISTS (SELECT FROM app.own_products WHERE product_number IS NOT NULL) THEN
            RAISE EXCEPTION 'partial product number backfill';
        END IF;
        WITH numbered AS (SELECT id, 100000 + row_number() OVER (ORDER BY created_at, id) AS n
                          FROM app.own_products)
        UPDATE app.own_products p SET product_number = numbered.n FROM numbered WHERE p.id = numbered.id;
        SELECT max(product_number) INTO hi FROM app.own_products;
        PERFORM setval('app.own_product_number_seq'::regclass,hi,true);
    END IF;
END $$;
ALTER TABLE app.own_products ALTER COLUMN product_number SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS own_products_number_key ON app.own_products(product_number);
CREATE OR REPLACE FUNCTION app.assign_own_product_number() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        IF NEW.product_number IS NOT NULL THEN
            RAISE EXCEPTION 'product number must be generated' USING ERRCODE='23514';
        END IF;
        NEW.product_number := nextval('app.own_product_number_seq'::regclass);
    ELSIF NEW.product_number IS DISTINCT FROM OLD.product_number THEN
        RAISE EXCEPTION 'product number is immutable' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER assign_own_product_number
BEFORE INSERT OR UPDATE OF product_number ON app.own_products
FOR EACH ROW EXECUTE FUNCTION app.assign_own_product_number();
