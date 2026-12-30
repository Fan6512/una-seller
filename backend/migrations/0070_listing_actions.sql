BEGIN;
CREATE TABLE IF NOT EXISTS app.meli_listing_actions (
 request_id uuid PRIMARY KEY,
 store_id uuid NOT NULL REFERENCES app.meli_store_connections(id),
 owner_user_id uuid NOT NULL REFERENCES app.users(id),
 parent_seller text NOT NULL, seller text NOT NULL,
 site_id text NOT NULL, logistic_type text NOT NULL, listing_id text NOT NULL,
 up_id text NOT NULL, input jsonb NOT NULL, location_accepted boolean NOT NULL DEFAULT false, task_id text NOT NULL DEFAULT '',
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','verified','rejected')),
 message text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS listing_actions_pending ON app.meli_listing_actions(store_id,up_id) WHERE state='pending' AND input->>'kind'<>'upload';
CREATE UNIQUE INDEX IF NOT EXISTS listing_actions_family_pending ON app.meli_listing_actions(store_id,site_id,(input->>'confirm')) WHERE state='pending' AND input->>'kind'='title';
ALTER TABLE app.meli_listing_actions ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.meli_listing_actions FROM PUBLIC;
COMMIT;
