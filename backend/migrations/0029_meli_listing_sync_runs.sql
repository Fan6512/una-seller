-- PUB-06A: one user-initiated all-site initialization run groups independent
-- site/logistic listing tasks. No automatic run is created by binding or reads.
CREATE TABLE IF NOT EXISTS app.meli_listing_sync_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    store_id uuid NOT NULL REFERENCES app.meli_store_connections(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    parent_seller_id text NOT NULL,
    total_scopes integer NOT NULL CHECK (total_scopes BETWEEN 1 AND 32),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS meli_listing_sync_runs_store_created_idx
    ON app.meli_listing_sync_runs(store_id, created_at DESC);

CREATE TABLE IF NOT EXISTS app.meli_listing_sync_run_tasks (
    run_id uuid NOT NULL REFERENCES app.meli_listing_sync_runs(id) ON DELETE CASCADE,
    task_id uuid NOT NULL UNIQUE REFERENCES app.meli_listing_tasks(id) ON DELETE CASCADE,
    site_id text NOT NULL,
    logistic_type text NOT NULL,
    PRIMARY KEY (run_id, site_id, logistic_type)
);

ALTER TABLE app.meli_listing_sync_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_listing_sync_run_tasks ENABLE ROW LEVEL SECURITY;
