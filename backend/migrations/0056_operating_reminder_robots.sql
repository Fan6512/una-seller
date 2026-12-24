-- Add channel dimension while preserving every historical WeChat row.
ALTER TABLE app.operating_reminder_settings
 ADD COLUMN IF NOT EXISTS wechat_enabled boolean NOT NULL DEFAULT true,
 ADD COLUMN IF NOT EXISTS feishu_enabled boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS feishu_ciphertext bytea,
 ADD COLUMN IF NOT EXISTS feishu_key_id text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS wecom_enabled boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS wecom_ciphertext bytea,
 ADD COLUMN IF NOT EXISTS wecom_key_id text NOT NULL DEFAULT '';
-- Existing 0055 accounts retain their prior WeChat behavior; new rows default off.
ALTER TABLE app.operating_reminder_settings ALTER COLUMN wechat_enabled SET DEFAULT false;
ALTER TABLE app.operating_reminder_settings ADD COLUMN IF NOT EXISTS wechat_daily_scan_at timestamptz, ADD COLUMN IF NOT EXISTS feishu_daily_scan_at timestamptz, ADD COLUMN IF NOT EXISTS wecom_daily_scan_at timestamptz;
ALTER TABLE app.operating_reminder_sends ADD COLUMN IF NOT EXISTS reservation_v2 boolean NOT NULL DEFAULT false;
ALTER TABLE app.operating_reminder_sends ADD COLUMN IF NOT EXISTS channel text NOT NULL DEFAULT 'wechat' CHECK(channel IN ('wechat','feishu','wecom'));
ALTER TABLE app.operating_reminder_items ADD COLUMN IF NOT EXISTS channel text NOT NULL DEFAULT 'wechat' CHECK(channel IN ('wechat','feishu','wecom'));
DO $$ BEGIN
 IF NOT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='app.operating_reminder_items'::regclass AND contype='p' AND array_length(conkey,1)=4) THEN
  ALTER TABLE app.operating_reminder_items DROP CONSTRAINT operating_reminder_items_pkey, ADD PRIMARY KEY(owner_user_id,day,item_hash,channel);
 END IF;
 IF EXISTS(SELECT 1 FROM pg_index WHERE indexrelid='app.operating_reminder_daily_once'::regclass AND (indnkeyatts=2 OR pg_get_expr(indpred,indrelid) NOT LIKE '%cancelled_at IS NULL%')) THEN
  DROP INDEX app.operating_reminder_daily_once;
  CREATE UNIQUE INDEX operating_reminder_daily_once ON app.operating_reminder_sends(owner_user_id,day,channel) WHERE kind='daily' AND cancelled_at IS NULL;
 END IF;
END $$;
