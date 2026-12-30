BEGIN;
SET LOCAL lock_timeout = '5s';

-- A missing batch is not negative submission evidence. Closing an unregistered
-- UUID creates an owner-scoped, durable tombstone. Never expire these receipts.
CREATE TABLE IF NOT EXISTS app.cbt_publication_batch_seals (
    owner_user_id uuid NOT NULL REFERENCES app.users(id),
    batch_id uuid NOT NULL,
    sealed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (owner_user_id,batch_id)
);
ALTER TABLE app.cbt_publication_batch_seals ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.cbt_publication_batch_seals FROM PUBLIC;

-- Same advisory lock as QueuePublication and the recovery endpoint; enforce
-- at the database boundary as well, including a late job INSERT from an older
-- binary. row_security=off raises (does not bypass RLS) if the role cannot
-- observe the tombstone instead of mistaking a filtered row for absence.
CREATE OR REPLACE FUNCTION app.reject_sealed_publication_batch() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog SET row_security = off AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(NEW.batch_id::text,0));
    IF EXISTS (SELECT FROM app.cbt_publication_batch_seals
               WHERE owner_user_id=NEW.owner_user_id AND batch_id=NEW.batch_id) THEN
        RAISE EXCEPTION 'publication batch sealed' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS cbt_publication_reject_sealed_batch ON app.cbt_publication_jobs;
CREATE TRIGGER cbt_publication_reject_sealed_batch BEFORE INSERT ON app.cbt_publication_jobs
    FOR EACH ROW EXECUTE FUNCTION app.reject_sealed_publication_batch();

COMMIT;
