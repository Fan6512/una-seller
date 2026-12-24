-- ACC-01: saved account preference, not a store authorization or product field.
CREATE TABLE IF NOT EXISTS app.user_title_preferences (
    owner_user_id uuid PRIMARY KEY REFERENCES app.users(id) ON DELETE CASCADE,
    mode text NOT NULL CHECK (mode IN ('platform_auto','localized')),
    revision bigint NOT NULL CHECK (revision > 0),
    updated_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE app.user_title_preferences ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.user_title_preferences FROM PUBLIC;
DO $$ DECLARE role_name text;
BEGIN
  FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role'] LOOP
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
      EXECUTE format('REVOKE ALL ON app.user_title_preferences FROM %I', role_name);
    END IF;
  END LOOP;
END $$;
