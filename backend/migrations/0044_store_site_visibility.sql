-- Desktop display preference only. No platform access or synchronization changes.
CREATE UNIQUE INDEX IF NOT EXISTS meli_store_connections_id_owner_uidx
    ON app.meli_store_connections (id, owner_user_id);

CREATE TABLE IF NOT EXISTS app.user_hidden_store_sites (
    owner_user_id uuid NOT NULL REFERENCES app.users(id) ON DELETE CASCADE,
    store_id uuid NOT NULL,
    site_id text NOT NULL CHECK (site_id ~ '^[A-Z][A-Z0-9]{2,7}$'),
    PRIMARY KEY (owner_user_id, store_id, site_id)
);
-- Also covers an isolated database that applied the earlier 0044 draft.
DO $migration$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid = 'app.user_hidden_store_sites'::regclass
          AND conname = 'user_hidden_store_sites_store_owner_fk') THEN
        ALTER TABLE app.user_hidden_store_sites
            ADD CONSTRAINT user_hidden_store_sites_store_owner_fk
            FOREIGN KEY (store_id, owner_user_id)
            REFERENCES app.meli_store_connections(id, owner_user_id) ON DELETE CASCADE;
    END IF;
END
$migration$;
CREATE INDEX IF NOT EXISTS user_hidden_store_sites_store_id_idx
    ON app.user_hidden_store_sites(store_id);
ALTER TABLE app.user_hidden_store_sites ENABLE ROW LEVEL SECURITY;
