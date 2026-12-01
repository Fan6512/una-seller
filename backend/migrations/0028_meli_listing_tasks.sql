-- PUB-06A: private durable listing scan tasks and unique discovered IDs.
-- Only the Go API/worker accesses these tables. No Data API policies or grants.
-- This is the first release schema, not an in-place upgrade for unpublished branch revisions.
-- If a development/QA database applied an earlier draft, manually drop only these four
-- PUB-06A task tables in FK order before rerunning api migrate:
--   DROP TABLE IF EXISTS app.meli_listing_sync_run_tasks;
--   DROP TABLE IF EXISTS app.meli_listing_sync_runs;
--   DROP TABLE IF EXISTS app.meli_listing_task_items;
--   DROP TABLE IF EXISTS app.meli_listing_tasks;
-- Do not put DROP statements here: migrations.Apply re-runs embedded SQL.
CREATE TABLE IF NOT EXISTS app.meli_listing_tasks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    store_id uuid NOT NULL REFERENCES app.meli_store_connections(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    parent_seller_id text NOT NULL,
    site_id text NOT NULL,
    logistic_type text NOT NULL,
    seller_id text NOT NULL,
    state text NOT NULL DEFAULT 'queued'
        CHECK (state IN ('queued','running','retry_wait','needs_review','completed','failed')),
    scroll_id text NOT NULL DEFAULT '',
    scan_complete boolean NOT NULL DEFAULT false,
    reported_total integer CHECK (reported_total >= 0),
    scan_restarts integer NOT NULL DEFAULT 0 CHECK (scan_restarts >= 0),
    incomplete_scan_retries integer NOT NULL DEFAULT 0 CHECK (incomplete_scan_retries >= 0),
    review jsonb CHECK (review IS NULL OR jsonb_typeof(review)='object'),
    next_due_at timestamptz NOT NULL DEFAULT now(),
    lease_token uuid,
    lease_until timestamptz,
    consecutive_failures integer NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    error_code text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    UNIQUE (store_id, site_id, logistic_type),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL)),
    CHECK ((state = 'running') = (lease_token IS NOT NULL)),
    CHECK ((state IN ('completed','failed')) = (finished_at IS NOT NULL)),
    CHECK (state <> 'completed' OR scan_complete)
);
CREATE INDEX IF NOT EXISTS meli_listing_tasks_due_idx
    ON app.meli_listing_tasks(next_due_at, id)
    WHERE state IN ('queued','running','retry_wait');

CREATE TABLE IF NOT EXISTS app.meli_listing_task_items (
    task_id uuid NOT NULL REFERENCES app.meli_listing_tasks(id) ON DELETE CASCADE,
    listing_id text NOT NULL CHECK (listing_id ~ '^[A-Z]{3}[0-9]{1,30}$'),
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending','saved','partial','skipped')),
    PRIMARY KEY (task_id, listing_id)
);
CREATE INDEX IF NOT EXISTS meli_listing_task_items_pending_idx
    ON app.meli_listing_task_items(task_id, listing_id) WHERE state = 'pending';

ALTER TABLE app.meli_listing_tasks ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.meli_listing_task_items ENABLE ROW LEVEL SECURITY;
