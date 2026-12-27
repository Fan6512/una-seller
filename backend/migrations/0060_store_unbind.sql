-- Preserve the unique live seller key used by deployed OAuth clients.
-- Archived rows use a reserved, non-numeric key outside the platform ID namespace.
ALTER TABLE app.meli_store_connections
    ADD COLUMN IF NOT EXISTS archived_seller_id text,
    ADD COLUMN IF NOT EXISTS last_unbound_at timestamptz,
    ADD COLUMN IF NOT EXISTS unbound_at timestamptz;
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app.meli_store_connections'::regclass AND conname='store_unbound_guard') THEN
        ALTER TABLE app.meli_store_connections ADD CONSTRAINT store_unbound_guard CHECK (
            (unbound_at IS NULL AND archived_seller_id IS NULL AND seller_id NOT LIKE 'archive:%')
            OR (unbound_at IS NOT NULL AND archived_seller_id IS NOT NULL AND archived_seller_id ~ '^[0-9]{1,64}$'
                AND seller_id='archive:'||id::text AND status='disconnected'
                AND access_token_ciphertext IS NULL AND refresh_token_ciphertext IS NULL
                AND access_token_expires_at IS NULL AND refresh_lock IS NULL AND refresh_lease_until IS NULL
                AND marketplaces='[]'::jsonb AND marketplaces_status='unverified'
                AND NOT operations_enabled AND NOT messages_enabled AND read_only_protection AND NOT publication_enabled)
        );
    END IF;
END $$;
CREATE INDEX IF NOT EXISTS store_archive_seller_idx ON app.meli_store_connections(archived_seller_id,unbound_at DESC) WHERE unbound_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS store_archive_expiry_idx ON app.meli_store_connections(unbound_at,id) WHERE unbound_at IS NOT NULL;
