-- Desktop display preference only. No platform access or synchronization changes.
CREATE TABLE IF NOT EXISTS app.user_hidden_store_sites (
    owner_user_id uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
    store_id uuid NOT NULL REFERENCES app.meli_store_connections(id) ON DELETE CASCADE,
    site_id text NOT NULL CHECK (site_id ~ '^[A-Z][A-Z0-9]{2,7}$'),
    PRIMARY KEY (owner_user_id, store_id, site_id)
);
CREATE INDEX IF NOT EXISTS user_hidden_store_sites_store_id_idx
    ON app.user_hidden_store_sites(store_id);
ALTER TABLE app.user_hidden_store_sites ENABLE ROW LEVEL SECURITY;
