-- Owner-owned notification preferences and conservative at-most-once dispatch.
CREATE TABLE IF NOT EXISTS app.operating_reminder_settings (
 owner_user_id uuid PRIMARY KEY REFERENCES app.users(id) ON DELETE CASCADE,
 settings jsonb NOT NULL CHECK (jsonb_typeof(settings)='object'),
 encrypted_send_key bytea,
 key_id text NOT NULL DEFAULT '',
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS app.operating_reminder_sends (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner_user_id uuid NOT NULL REFERENCES app.operating_reminder_settings(owner_user_id) ON DELETE CASCADE,
 day date NOT NULL,
 kind text NOT NULL CHECK(kind IN ('daily','urgent','test')),
 state text NOT NULL DEFAULT 'unknown' CHECK(state IN ('unknown','accepted','rejected')),
 created_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE app.operating_reminder_sends ADD COLUMN IF NOT EXISTS permitted_at timestamptz, ADD COLUMN IF NOT EXISTS cancelled_at timestamptz;
CREATE INDEX IF NOT EXISTS operating_reminder_sends_owner_day ON app.operating_reminder_sends(owner_user_id,day);
CREATE UNIQUE INDEX IF NOT EXISTS operating_reminder_daily_once ON app.operating_reminder_sends(owner_user_id,day) WHERE kind='daily';
CREATE TABLE IF NOT EXISTS app.operating_reminder_items (
 owner_user_id uuid NOT NULL REFERENCES app.operating_reminder_settings(owner_user_id) ON DELETE CASCADE,
 day date NOT NULL,
 item_hash text NOT NULL CHECK (item_hash ~ '^[0-9a-f]{64}$'),
 PRIMARY KEY(owner_user_id,day,item_hash)
);
ALTER TABLE app.operating_reminder_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.operating_reminder_sends ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.operating_reminder_items ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.operating_reminder_settings,app.operating_reminder_sends,app.operating_reminder_items FROM PUBLIC;
