-- No default allowance. One operator-provisioned row per account is shared
-- by every process, bucket profile and operation; no client-accessible policy.
CREATE TABLE IF NOT EXISTS app.media_cos_daily_usage (
    owner_user_id uuid PRIMARY KEY REFERENCES app.users(id),
    request_limit bigint NOT NULL CHECK (request_limit > 0),
    byte_limit bigint NOT NULL CHECK (byte_limit > 0),
    usage_day date NOT NULL DEFAULT ((CURRENT_TIMESTAMP AT TIME ZONE 'UTC')::date),
    reserved_requests bigint NOT NULL DEFAULT 0 CHECK (reserved_requests >= 0),
    reserved_bytes bigint NOT NULL DEFAULT 0 CHECK (reserved_bytes >= 0)
);
ALTER TABLE app.media_cos_daily_usage ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.media_cos_daily_usage FROM PUBLIC;
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='anon') THEN
        REVOKE ALL ON app.media_cos_daily_usage FROM anon;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='authenticated') THEN
        REVOKE ALL ON app.media_cos_daily_usage FROM authenticated;
    END IF;
END;
$$;
