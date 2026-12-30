-- Never mix a local refusal with evidence of a platform write or release.
CREATE TABLE IF NOT EXISTS app.cbt_publication_skips (
    request_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    own_product_id uuid NOT NULL REFERENCES app.own_products(id),
    store_id uuid NOT NULL REFERENCES app.meli_store_connections(id),
    product_revision bigint NOT NULL CHECK (product_revision > 0),
    site_id text NOT NULL CHECK (site_id IN ('MLA','MLB','MLC','MLM','MCO')),
    reason text NOT NULL CHECK (length(reason) BETWEEN 1 AND 500),
    submitted_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS cbt_publication_skips_owner_time
    ON app.cbt_publication_skips(owner_user_id,submitted_at DESC,request_id DESC);
ALTER TABLE app.cbt_publication_skips ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.cbt_publication_skips FROM PUBLIC;
