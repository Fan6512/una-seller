-- Information center: at most one confirmed observation snapshot per store.
-- Not a platform authorization or task queue. The Go API is the sole reader/writer.
CREATE TABLE IF NOT EXISTS app.meli_store_information (
    store_id uuid PRIMARY KEY,
    owner_user_id uuid NOT NULL,
    scope_key text NOT NULL CHECK (scope_key ~ '^[0-9a-f]{64}$'),
    snapshot jsonb NOT NULL CHECK (jsonb_typeof(snapshot) = 'object' AND octet_length(snapshot::text) <= 262144),
    checked_at timestamptz NOT NULL,
    FOREIGN KEY (store_id, owner_user_id)
        REFERENCES app.meli_store_connections(id, owner_user_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS meli_store_information_owner_idx ON app.meli_store_information(owner_user_id);
ALTER TABLE app.meli_store_information ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.meli_store_information FROM PUBLIC;
DO $$ DECLARE role_name text;
BEGIN
  FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role'] LOOP
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
      EXECUTE format('REVOKE ALL ON app.meli_store_information FROM %I', role_name);
    END IF;
  END LOOP;
END $$;
