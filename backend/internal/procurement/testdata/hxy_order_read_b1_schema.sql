-- PUR-HXY-ORDER-READ-B1: disposable PostgreSQL only, never embedded by migrations.Apply.
-- Bindings are admitted by a future authenticated, independent merchant source,
-- not by this schema or an order response. This slice seeds synthetic rows only.
BEGIN;
CREATE TABLE IF NOT EXISTS app.procurement_hxy_shop_bindings (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner_user_id uuid NOT NULL,
 account_id uuid NOT NULL REFERENCES app.procurement_accounts(id) ON DELETE RESTRICT,
 store_id uuid NOT NULL,
 parent_seller_id text NOT NULL CHECK(parent_seller_id ~ '^[1-9][0-9]{0,29}$'),
 child_seller_id text NOT NULL CHECK(child_seller_id ~ '^[1-9][0-9]{0,29}$'),
 site_id text NOT NULL CHECK(site_id='MLB'),
 logistic_type text NOT NULL CHECK(logistic_type='remote'),
 store_generation uuid NOT NULL,
 tenant text NOT NULL CHECK(octet_length(tenant) BETWEEN 1 AND 128),
 customer_id text NOT NULL CHECK(customer_id ~ '^[A-Za-z0-9_-]{1,128}$'),
 external_account_id text NOT NULL CHECK(external_account_id ~ '^[A-Za-z0-9_-]{1,128}$'),
 shop_id text NOT NULL CHECK(shop_id ~ '^[A-Za-z0-9_-]{1,128}$'),
 platform_shop_id text NOT NULL CHECK(platform_shop_id ~ '^[A-Za-z0-9_-]{1,128}$'),
 binding_revision bigint NOT NULL DEFAULT 1 CHECK(binding_revision>0),
 auth_revision bigint NOT NULL CHECK(auth_revision>0),
 credential_revision bigint NOT NULL CHECK(credential_revision>0),
 active boolean NOT NULL DEFAULT true,
 UNIQUE(id,owner_user_id)
);
-- Keep the prior binding intact on closure. A future independent reconfirmation
-- uses a new immutable binding ID; it does not move historical approvals.
CREATE UNIQUE INDEX IF NOT EXISTS procurement_hxy_one_shop_binding ON app.procurement_hxy_shop_bindings
 (owner_user_id,account_id,store_id,site_id,logistic_type) WHERE active;
CREATE OR REPLACE FUNCTION app.guard_test_hxy_shop_binding() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
 IF ROW(NEW.id,NEW.owner_user_id,NEW.account_id,NEW.store_id,NEW.parent_seller_id,NEW.child_seller_id,
        NEW.site_id,NEW.logistic_type,NEW.store_generation,NEW.tenant,NEW.customer_id,NEW.external_account_id,
        NEW.shop_id,NEW.platform_shop_id,NEW.auth_revision,NEW.credential_revision)
 IS DISTINCT FROM
    ROW(OLD.id,OLD.owner_user_id,OLD.account_id,OLD.store_id,OLD.parent_seller_id,OLD.child_seller_id,
        OLD.site_id,OLD.logistic_type,OLD.store_generation,OLD.tenant,OLD.customer_id,OLD.external_account_id,
        OLD.shop_id,OLD.platform_shop_id,OLD.auth_revision,OLD.credential_revision)
 OR NEW.binding_revision<OLD.binding_revision OR (NEW.active AND NOT OLD.active)
 OR (OLD.active AND NOT NEW.active AND NEW.binding_revision<=OLD.binding_revision)
 THEN RAISE EXCEPTION 'immutable HXY binding or revision' USING ERRCODE='23514'; END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS guard_test_hxy_shop_binding ON app.procurement_hxy_shop_bindings;
CREATE TRIGGER guard_test_hxy_shop_binding BEFORE UPDATE ON app.procurement_hxy_shop_bindings
 FOR EACH ROW EXECUTE FUNCTION app.guard_test_hxy_shop_binding();

CREATE TABLE IF NOT EXISTS app.procurement_hxy_order_read_approvals (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 binding_id uuid NOT NULL,
 owner_user_id uuid NOT NULL,
 order_id text NOT NULL CHECK(order_id ~ '^[0-9]{1,30}$'),
 binding_revision bigint NOT NULL CHECK(binding_revision>0),
 order_updated_at timestamptz NOT NULL,
 purchase_updated_at timestamptz,
 approved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 valid_through timestamptz NOT NULL,
 state text NOT NULL DEFAULT 'approved' CHECK(state IN ('approved','running','observed','not_observed','stopped')),
 pages_reserved integer NOT NULL DEFAULT 0 CHECK(pages_reserved BETWEEN 0 AND 6),
 projection jsonb,
 FOREIGN KEY(binding_id,owner_user_id) REFERENCES app.procurement_hxy_shop_bindings(id,owner_user_id) ON DELETE RESTRICT,
 CHECK(valid_through>approved_at AND valid_through<=approved_at+interval '5 minutes'),
 CHECK((state='approved' AND pages_reserved=0 AND projection IS NULL)
   OR (state IN ('running','stopped') AND projection IS NULL)
   OR (state='not_observed' AND pages_reserved=6 AND projection IS NULL)
   OR (state='observed' AND pages_reserved=6 AND projection IS NOT NULL AND jsonb_typeof(projection)='object' AND octet_length(projection::text)<=1024))
);
CREATE UNIQUE INDEX IF NOT EXISTS procurement_hxy_one_order_read ON app.procurement_hxy_order_read_approvals
 (binding_id,order_id) WHERE state IN ('approved','running');
-- Durable receipt transitions are append/forward only, even if another worker
-- or a later test client attempts to reset an already consumed approval.
CREATE OR REPLACE FUNCTION app.guard_test_hxy_order_read() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
 IF TG_OP='INSERT' THEN
    IF NEW.state<>'approved' OR NEW.pages_reserved<>0 OR NEW.projection IS NOT NULL OR NEW.approved_at>clock_timestamp() THEN
      RAISE EXCEPTION 'new HXY approval must be current and unconsumed' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
 ELSIF TG_OP='DELETE' THEN
    RAISE EXCEPTION 'HXY read receipts cannot be deleted' USING ERRCODE='23514';
 END IF;
 IF ROW(NEW.id,NEW.binding_id,NEW.owner_user_id,NEW.order_id,NEW.binding_revision,NEW.order_updated_at,
        NEW.purchase_updated_at,NEW.approved_at,NEW.valid_through)
 IS DISTINCT FROM ROW(OLD.id,OLD.binding_id,OLD.owner_user_id,OLD.order_id,OLD.binding_revision,OLD.order_updated_at,
        OLD.purchase_updated_at,OLD.approved_at,OLD.valid_through)
 OR NOT ((OLD.state='approved' AND NEW.state='running' AND NEW.pages_reserved=0 AND OLD.valid_through>clock_timestamp())
      OR (OLD.state='approved' AND NEW.state='stopped' AND NEW.pages_reserved=0 AND OLD.valid_through<=clock_timestamp())
      OR (OLD.state='running' AND NEW.state='running' AND NEW.pages_reserved=OLD.pages_reserved+1 AND NEW.pages_reserved<=6 AND OLD.valid_through>clock_timestamp())
      OR (OLD.state='running' AND NEW.state='stopped' AND NEW.pages_reserved=OLD.pages_reserved)
      OR (OLD.state='running' AND NEW.state IN ('observed','not_observed') AND NEW.pages_reserved=OLD.pages_reserved AND OLD.valid_through>clock_timestamp()))
 THEN RAISE EXCEPTION 'invalid HXY order read transition' USING ERRCODE='23514'; END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS guard_test_hxy_order_read ON app.procurement_hxy_order_read_approvals;
CREATE TRIGGER guard_test_hxy_order_read BEFORE INSERT OR UPDATE OR DELETE ON app.procurement_hxy_order_read_approvals
 FOR EACH ROW EXECUTE FUNCTION app.guard_test_hxy_order_read();
ALTER TABLE app.procurement_hxy_shop_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.procurement_hxy_order_read_approvals ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.procurement_hxy_shop_bindings,app.procurement_hxy_order_read_approvals FROM PUBLIC;
COMMIT;
