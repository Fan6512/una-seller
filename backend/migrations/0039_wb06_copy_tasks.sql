-- WB-06C: single selected-source copy, not a permanent source identity map.
-- 0038 is reserved by IMG-01A/B; frozen 0037 never enters main.
CREATE TABLE IF NOT EXISTS app.meli_copy_tasks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
    request_id uuid NOT NULL,
    store_id uuid NOT NULL,
    merchant_id text NOT NULL CHECK (merchant_id ~ '^[0-9]{1,30}$'),
    child_seller_id text NOT NULL CHECK (child_seller_id ~ '^[0-9]{1,30}$'),
    site_id text NOT NULL CHECK (site_id ~ '^[A-Z]{3}$' AND site_id <> 'CBT'),
    logistic_type text NOT NULL CHECK (length(logistic_type) BETWEEN 1 AND 64),
    item_id text NOT NULL CHECK (item_id ~ '^[A-Z]{3}[0-9]{1,30}$' AND left(item_id,3)=site_id),
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','retry_wait','needs_review','completed','cancelled')),
    lease_token uuid,
    lease_until timestamptz,
    next_due_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    failures integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
    checkpoint bytea CHECK (checkpoint IS NULL OR octet_length(checkpoint) <= 16777216),
    error_code text NOT NULL DEFAULT '' CHECK (length(error_code)<=80),
    product_id uuid,
    publication_blocked boolean NOT NULL DEFAULT true,
    image_plan jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(image_plan)='array'),
    review jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(review)='array'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz,
    UNIQUE(owner_user_id,request_id),
    UNIQUE(product_id),
    FOREIGN KEY(product_id,owner_user_id) REFERENCES app.own_products(id,owner_user_id)
        ON DELETE SET NULL (product_id),
    CHECK ((state='running') = (lease_token IS NOT NULL AND lease_until IS NOT NULL)),
    CHECK (state='running' OR (lease_token IS NULL AND lease_until IS NULL)),
    CHECK (state IN ('completed','needs_review','cancelled') OR finished_at IS NULL),
    CHECK (state NOT IN ('completed','needs_review','cancelled') OR finished_at IS NOT NULL),
    CHECK (product_id IS NULL OR state='completed'),
    CHECK (state NOT IN ('completed','needs_review','cancelled') OR checkpoint IS NULL),
    CHECK (publication_blocked OR state='completed')
);
CREATE INDEX IF NOT EXISTS meli_copy_tasks_due_idx ON app.meli_copy_tasks(next_due_at,id)
    WHERE state IN ('queued','retry_wait');
CREATE INDEX IF NOT EXISTS meli_copy_tasks_lease_idx ON app.meli_copy_tasks(lease_until,id)
    WHERE state='running';
ALTER TABLE app.meli_copy_tasks ENABLE ROW LEVEL SECURITY;
