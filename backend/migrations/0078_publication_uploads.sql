-- Operator-only approval. Keys are the saved URL or managed original ID,
-- values are verified private asset IDs. Never accept this mapping via HTTP.
CREATE TABLE IF NOT EXISTS app.cbt_picture_grants (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner_user_id uuid NOT NULL REFERENCES app.users(id),
 own_product_id uuid NOT NULL REFERENCES app.own_products(id),
 store_id uuid NOT NULL REFERENCES app.meli_store_connections(id),
 product_revision bigint NOT NULL CHECK(product_revision>0),
 site_id text NOT NULL CHECK(site_id IN ('MLA','MLB','MLC','MLM','MCO')),
 parent_seller_id text NOT NULL, site_seller_id text NOT NULL,
 listing_type_id text NOT NULL CHECK(listing_type_id IN ('gold_pro','gold_special')),
 approved_until timestamptz NOT NULL,
 assets jsonb NOT NULL CHECK(jsonb_typeof(assets)='object' AND assets<>'{}'),
 receipts jsonb NOT NULL DEFAULT '{}',
 pending_asset uuid,
 completed_at timestamptz,
 UNIQUE(owner_user_id,own_product_id,product_revision,store_id,site_id)
);
ALTER TABLE app.cbt_picture_grants ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.cbt_picture_grants FROM PUBLIC;
