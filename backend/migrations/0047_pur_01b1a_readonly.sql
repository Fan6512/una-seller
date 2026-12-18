-- PUR-01B1A: isolated, read-only HXY persistence. Explicit migration only.
CREATE TABLE IF NOT EXISTS app.procurement_accounts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner_user_id uuid NOT NULL,
 provider text NOT NULL DEFAULT 'hxy' CHECK(provider='hxy'),
 account_name text NOT NULL CHECK(char_length(btrim(account_name)) BETWEEN 1 AND 120),
 base_url text NOT NULL CHECK(char_length(base_url) BETWEEN 1 AND 500),
 canonical_tenant text, external_account_id text,
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','active','disconnected')),
 encrypted_credentials bytea, key_id text,
 credential_revision bigint NOT NULL DEFAULT 1 CHECK(credential_revision>0),
 auth_revision bigint NOT NULL DEFAULT 1 CHECK(auth_revision>0),
 lease_token uuid, lease_until timestamptz, sync_epoch bigint NOT NULL DEFAULT 0 CHECK(sync_epoch>=0),
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK((canonical_tenant IS NULL)=(external_account_id IS NULL)),
 CHECK(canonical_tenant IS NULL OR (canonical_tenant=btrim(canonical_tenant) AND octet_length(canonical_tenant) BETWEEN 1 AND 128)),
 CHECK(external_account_id IS NULL OR (external_account_id=btrim(external_account_id) AND octet_length(external_account_id) BETWEEN 1 AND 128)),
 CHECK((encrypted_credentials IS NULL)=(key_id IS NULL)),
 CHECK(key_id IS NULL OR char_length(key_id) BETWEEN 1 AND 64),
 CHECK(encrypted_credentials IS NULL OR octet_length(encrypted_credentials) BETWEEN 30 AND 8192),
 CHECK(status<>'active' OR (canonical_tenant IS NOT NULL AND encrypted_credentials IS NOT NULL)),
 CHECK(status<>'disconnected' OR encrypted_credentials IS NULL),
 CHECK((lease_token IS NULL)=(lease_until IS NULL)), CHECK(lease_token IS NULL OR status='active')
);
CREATE UNIQUE INDEX IF NOT EXISTS procurement_accounts_identity_unique ON app.procurement_accounts(provider,canonical_tenant,external_account_id) WHERE external_account_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS procurement_accounts_owner_status ON app.procurement_accounts(owner_user_id,status,id);
CREATE OR REPLACE FUNCTION app.guard_procurement_account_identity() RETURNS trigger LANGUAGE plpgsql AS $p$
BEGIN
 IF NEW.id IS DISTINCT FROM OLD.id OR NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id OR NEW.provider IS DISTINCT FROM OLD.provider
 OR (OLD.canonical_tenant IS NOT NULL AND (NEW.canonical_tenant IS DISTINCT FROM OLD.canonical_tenant OR NEW.external_account_id IS DISTINCT FROM OLD.external_account_id))
 OR NEW.base_url IS DISTINCT FROM OLD.base_url OR NEW.credential_revision<OLD.credential_revision OR NEW.auth_revision<OLD.auth_revision OR NEW.sync_epoch<OLD.sync_epoch THEN
 RAISE EXCEPTION 'immutable procurement identity or revision regression' USING ERRCODE='23514';
 END IF; RETURN NEW;
END;
$p$;
DROP TRIGGER IF EXISTS procurement_account_identity_guard ON app.procurement_accounts;
CREATE TRIGGER procurement_account_identity_guard BEFORE UPDATE ON app.procurement_accounts FOR EACH ROW EXECUTE FUNCTION app.guard_procurement_account_identity();

CREATE TABLE IF NOT EXISTS app.procurement_warehouses (
 account_id uuid NOT NULL REFERENCES app.procurement_accounts(id) ON DELETE RESTRICT,
 warehouse_id text NOT NULL CHECK(warehouse_id=btrim(warehouse_id) AND octet_length(warehouse_id) BETWEEN 1 AND 128),
 name text, status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','disabled')),
 revision bigint NOT NULL DEFAULT 1 CHECK(revision>0), observed_at timestamptz NOT NULL,
 auth_revision bigint NOT NULL CHECK(auth_revision>0), PRIMARY KEY(account_id,warehouse_id)
);
CREATE INDEX IF NOT EXISTS procurement_warehouses_account_status ON app.procurement_warehouses(account_id,status,warehouse_id);

CREATE TABLE IF NOT EXISTS app.warehouse_sku_mapping (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL REFERENCES app.procurement_accounts(id) ON DELETE RESTRICT,
 store_id uuid NOT NULL,
 parent_seller_id text NOT NULL CHECK(parent_seller_id=btrim(parent_seller_id) AND octet_length(parent_seller_id) BETWEEN 1 AND 128),
 site_id text NOT NULL CHECK(site_id ~ '^[A-Z]{3,8}$'),
 logistic_type text NOT NULL CHECK(char_length(logistic_type) BETWEEN 1 AND 40),
 child_seller_id text NOT NULL CHECK(child_seller_id=btrim(child_seller_id) AND octet_length(child_seller_id) BETWEEN 1 AND 128),
 item_id text NOT NULL CHECK(item_id=btrim(item_id) AND octet_length(item_id) BETWEEN 1 AND 128),
 variant_key text NOT NULL CHECK(variant_key='single' OR (variant_key ~ '^variation:[0-9]+),
 goods_id text NOT NULL CHECK(goods_id=btrim(goods_id) AND octet_length(goods_id) BETWEEN 1 AND 128),
 goods_sku_id text NOT NULL CHECK(goods_sku_id=btrim(goods_sku_id) AND octet_length(goods_sku_id) BETWEEN 1 AND 128),
 spec_summary text NOT NULL DEFAULT '' CHECK(octet_length(spec_summary)<=1024), outer_id text CHECK(outer_id IS NULL OR (outer_id=btrim(outer_id) AND octet_length(outer_id) BETWEEN 1 AND 128)),
 unit_ratio integer NOT NULL DEFAULT 1 CHECK(unit_ratio=1),
 unit_cost_cny numeric CHECK(unit_cost_cny IS NULL OR (unit_cost_cny BETWEEN 0 AND 99999999999999.99 AND unit_cost_cny=trunc(unit_cost_cny,2))),
 status text NOT NULL DEFAULT 'confirmed' CHECK(status IN ('confirmed','invalid')),
 confirmed_by uuid NOT NULL, confirmed_at timestamptz NOT NULL,
 revision bigint NOT NULL DEFAULT 1 CHECK(revision>0), auth_revision bigint NOT NULL CHECK(auth_revision>0)
);
CREATE UNIQUE INDEX IF NOT EXISTS warehouse_sku_mapping_active_sale_key ON app.warehouse_sku_mapping(account_id,parent_seller_id,site_id,logistic_type,child_seller_id,item_id,variant_key) WHERE status='confirmed';
CREATE INDEX IF NOT EXISTS warehouse_sku_mapping_goods_sku ON app.warehouse_sku_mapping(account_id,goods_sku_id);

CREATE TABLE IF NOT EXISTS app.warehouse_stock_cache (
 account_id uuid NOT NULL, warehouse_id text NOT NULL,
 goods_sku_id text NOT NULL CHECK(goods_sku_id=btrim(goods_sku_id) AND octet_length(goods_sku_id) BETWEEN 1 AND 128),
 goods_id text NOT NULL CHECK(goods_id=btrim(goods_id) AND octet_length(goods_id) BETWEEN 1 AND 128),
 outer_id text CHECK(outer_id IS NULL OR (outer_id=btrim(outer_id) AND octet_length(outer_id) BETWEEN 1 AND 128)), goods_sku_warehouse_id text CHECK(goods_sku_warehouse_id IS NULL OR (goods_sku_warehouse_id=btrim(goods_sku_warehouse_id) AND octet_length(goods_sku_warehouse_id) BETWEEN 1 AND 128)),
 stock bigint CHECK(stock IS NULL OR stock>=0), available bigint CHECK(available IS NULL OR available>=0),
 locked bigint CHECK(locked IS NULL OR locked>=0), on_way bigint CHECK(on_way IS NULL OR on_way>=0),
 observed_at timestamptz NOT NULL, sync_epoch bigint NOT NULL CHECK(sync_epoch>0),
 auth_revision bigint NOT NULL CHECK(auth_revision>0), warehouse_revision bigint NOT NULL CHECK(warehouse_revision>0),
 status text NOT NULL CHECK(status IN ('current','stale')),
 PRIMARY KEY(account_id,warehouse_id,goods_sku_id),
 FOREIGN KEY(account_id,warehouse_id) REFERENCES app.procurement_warehouses(account_id,warehouse_id) ON DELETE RESTRICT,
 CHECK(status<>'current' OR available IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS warehouse_stock_cache_sku_warehouse ON app.warehouse_stock_cache(account_id,goods_sku_id,warehouse_id);
ALTER TABLE app.procurement_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.procurement_warehouses ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.warehouse_sku_mapping ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.warehouse_stock_cache ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.procurement_accounts,app.procurement_warehouses,app.warehouse_sku_mapping,app.warehouse_stock_cache FROM PUBLIC;
COMMENT ON TABLE app.warehouse_stock_cache IS 'Latest HXY stock observation only; not a reservation or inventory ledger.';
 AND octet_length(variant_key)<=128)),
 goods_id text NOT NULL CHECK(goods_id=btrim(goods_id) AND octet_length(goods_id) BETWEEN 1 AND 128),
 goods_sku_id text NOT NULL CHECK(goods_sku_id=btrim(goods_sku_id) AND octet_length(goods_sku_id) BETWEEN 1 AND 128),
 spec_summary text NOT NULL DEFAULT '', outer_id text,
 unit_ratio integer NOT NULL DEFAULT 1 CHECK(unit_ratio=1),
 unit_cost_cny numeric CHECK(unit_cost_cny IS NULL OR (unit_cost_cny BETWEEN 0 AND 99999999999999.99 AND unit_cost_cny=trunc(unit_cost_cny,2))),
 status text NOT NULL DEFAULT 'confirmed' CHECK(status IN ('confirmed','invalid')),
 confirmed_by uuid NOT NULL, confirmed_at timestamptz NOT NULL,
 revision bigint NOT NULL DEFAULT 1 CHECK(revision>0), auth_revision bigint NOT NULL CHECK(auth_revision>0)
);
CREATE UNIQUE INDEX IF NOT EXISTS warehouse_sku_mapping_active_sale_key ON app.warehouse_sku_mapping(account_id,parent_seller_id,site_id,logistic_type,child_seller_id,item_id,variant_key) WHERE status='confirmed';
CREATE INDEX IF NOT EXISTS warehouse_sku_mapping_goods_sku ON app.warehouse_sku_mapping(account_id,goods_sku_id);

CREATE TABLE IF NOT EXISTS app.warehouse_stock_cache (
 account_id uuid NOT NULL, warehouse_id text NOT NULL,
 goods_sku_id text NOT NULL CHECK(goods_sku_id=btrim(goods_sku_id) AND octet_length(goods_sku_id) BETWEEN 1 AND 128),
 goods_id text NOT NULL CHECK(goods_id=btrim(goods_id) AND octet_length(goods_id) BETWEEN 1 AND 128),
 outer_id text, goods_sku_warehouse_id text,
 stock bigint CHECK(stock IS NULL OR stock>=0), available bigint CHECK(available IS NULL OR available>=0),
 locked bigint CHECK(locked IS NULL OR locked>=0), on_way bigint CHECK(on_way IS NULL OR on_way>=0),
 observed_at timestamptz NOT NULL, sync_epoch bigint NOT NULL CHECK(sync_epoch>0),
 auth_revision bigint NOT NULL CHECK(auth_revision>0), warehouse_revision bigint NOT NULL CHECK(warehouse_revision>0),
 status text NOT NULL CHECK(status IN ('current','stale')),
 PRIMARY KEY(account_id,warehouse_id,goods_sku_id),
 FOREIGN KEY(account_id,warehouse_id) REFERENCES app.procurement_warehouses(account_id,warehouse_id) ON DELETE RESTRICT,
 CHECK(status<>'current' OR available IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS warehouse_stock_cache_sku_warehouse ON app.warehouse_stock_cache(account_id,goods_sku_id,warehouse_id);
ALTER TABLE app.procurement_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.procurement_warehouses ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.warehouse_sku_mapping ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.warehouse_stock_cache ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.procurement_accounts,app.procurement_warehouses,app.warehouse_sku_mapping,app.warehouse_stock_cache FROM PUBLIC;
COMMENT ON TABLE app.warehouse_stock_cache IS 'Latest HXY stock observation only; not a reservation or inventory ledger.';
