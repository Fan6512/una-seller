BEGIN;
CREATE TABLE IF NOT EXISTS app.cbt_publication_jobs (
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    batch_id uuid NOT NULL,
    own_product_id uuid NOT NULL REFERENCES app.own_products(id),
    store_id uuid NOT NULL REFERENCES app.meli_store_connections(id),
    position integer NOT NULL,
    settings jsonb NOT NULL,
    generation integer NOT NULL DEFAULT 0,
    targets jsonb NOT NULL,
    reasons jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    lease uuid,
    lease_until timestamptz,
    done boolean NOT NULL DEFAULT false,
    PRIMARY KEY(owner_user_id,batch_id,own_product_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS cbt_publication_one_job
 ON app.cbt_publication_jobs(owner_user_id,store_id,own_product_id) WHERE NOT done;
CREATE INDEX IF NOT EXISTS cbt_publication_pending
 ON app.cbt_publication_jobs(created_at,position) WHERE NOT done;
CREATE INDEX IF NOT EXISTS cbt_publication_jobs_history
 ON app.cbt_publication_jobs(owner_user_id,created_at DESC,batch_id);
ALTER TABLE app.cbt_publication_jobs ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.cbt_publication_jobs FROM PUBLIC;
ALTER TABLE app.cbt_publication_attempts ADD COLUMN IF NOT EXISTS batch_id uuid;
CREATE INDEX IF NOT EXISTS cbt_publication_attempt_batch ON app.cbt_publication_attempts
 (owner_user_id,batch_id,own_product_id,site_id,submitted_at DESC) WHERE batch_id IS NOT NULL;
COMMIT;
