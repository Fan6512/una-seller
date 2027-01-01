-- Procurement read authorization epoch; no procurement tables or route.
-- Apply only with the paired API binary, after stopping every old writer.
BEGIN;
SET LOCAL lock_timeout = '5s';
ALTER TABLE app.meli_store_connections ADD COLUMN IF NOT EXISTS procurement_generation uuid NOT NULL DEFAULT gen_random_uuid();
DO $$ BEGIN
 IF NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid='app.meli_store_connections'::regclass
   AND conname='procurement_generation_nonzero') THEN
  ALTER TABLE app.meli_store_connections ADD CONSTRAINT procurement_generation_nonzero
    CHECK(procurement_generation <> '00000000-0000-0000-0000-000000000000'::uuid);
 END IF;
END $$;

-- Do not treat a partial/ambiguous/synthetic label as a complete current
-- mapping. Same-site distinct logistic tuples can coexist; a child reused in
-- another site or duplicate tuple is not a verified procurement scope.
CREATE OR REPLACE FUNCTION app.procurement_marketplaces_valid(markets jsonb,parent text) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT SET search_path=pg_catalog AS $$
 SELECT CASE WHEN jsonb_typeof(markets)<>'array' OR parent !~ '^[1-9][0-9]{0,63}$' THEN false
 ELSE jsonb_array_length(markets) BETWEEN 1 AND 32
 AND NOT EXISTS (SELECT FROM jsonb_array_elements(markets) m WHERE NOT COALESCE(
    jsonb_typeof(m)='object'
    AND jsonb_typeof(m->'site_id')='string' AND m->>'site_id' ~ '^[A-Z]{3,8}$' AND m->>'site_id'<>'CBT'
    AND jsonb_typeof(m->'logistic_type')='string' AND m->>'logistic_type' ~ '^[a-z][a-z0-9_-]{0,39}$'
    AND jsonb_typeof(m->'user_id') IN ('number','string') AND m->>'user_id' ~ '^[1-9][0-9]{0,63}$'
    AND m->>'user_id'<>parent, false))
 AND NOT EXISTS (SELECT FROM jsonb_array_elements(markets) m GROUP BY m->>'site_id',m->>'logistic_type' HAVING count(*)<>1)
 AND NOT EXISTS (SELECT FROM jsonb_array_elements(markets) m GROUP BY m->>'user_id' HAVING count(DISTINCT m->>'site_id')<>1)
 END
$$;

CREATE OR REPLACE FUNCTION app.rotate_procurement_generation() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  -- Never adopt a caller-supplied generation for a new connection.
  NEW.procurement_generation:=gen_random_uuid();
  RETURN NEW;
 END IF;

 IF ROW(NEW.id,NEW.owner_user_id,NEW.seller_id,NEW.status,NEW.marketplaces_status,NEW.marketplaces,
        NEW.operations_enabled,NEW.archived_seller_id,NEW.unbound_at,NEW.last_unbound_at)
    IS DISTINCT FROM
    ROW(OLD.id,OLD.owner_user_id,OLD.seller_id,OLD.status,OLD.marketplaces_status,OLD.marketplaces,
        OLD.operations_enabled,OLD.archived_seller_id,OLD.unbound_at,OLD.last_unbound_at) THEN
  NEW.procurement_generation:=gen_random_uuid();
 ELSIF NEW.procurement_generation IS NULL THEN
  -- NULL is a transient request emitted only by the existing successful
  -- owner+lease refresh CAS. NOT NULL remains a storage invariant. This marker
  -- grants no permission; an incomplete/expired/unknown transition rotates.
  IF OLD.status='connected' AND OLD.operations_enabled AND OLD.unbound_at IS NULL
     AND OLD.archived_seller_id IS NULL AND OLD.marketplaces_status='verified'
     AND app.procurement_marketplaces_valid(OLD.marketplaces,OLD.seller_id)
     AND OLD.refresh_lock IS NOT NULL AND OLD.refresh_lease_until>clock_timestamp()
     AND NEW.refresh_lock IS NULL AND NEW.refresh_lease_until IS NULL
     AND octet_length(OLD.access_token_ciphertext)>0 AND octet_length(OLD.refresh_token_ciphertext)>0
     AND octet_length(NEW.access_token_ciphertext)>0 AND octet_length(NEW.refresh_token_ciphertext)>0
     AND NEW.access_token_ciphertext IS DISTINCT FROM OLD.access_token_ciphertext
     AND NEW.refresh_token_ciphertext IS DISTINCT FROM OLD.refresh_token_ciphertext
     AND NEW.access_token_expires_at>clock_timestamp() THEN
   NEW.procurement_generation:=OLD.procurement_generation;
  ELSE
   NEW.procurement_generation:=gen_random_uuid();
  END IF;
 ELSIF NEW.procurement_generation IS DISTINCT FROM OLD.procurement_generation
   OR ROW(NEW.access_token_ciphertext,NEW.refresh_token_ciphertext,NEW.access_token_expires_at)
        IS DISTINCT FROM ROW(OLD.access_token_ciphertext,OLD.refresh_token_ciphertext,OLD.access_token_expires_at)
   OR (ROW(NEW.refresh_lock,NEW.refresh_lease_until)
        IS DISTINCT FROM ROW(OLD.refresh_lock,OLD.refresh_lease_until)
       AND NOT COALESCE(OLD.refresh_lock IS NULL AND OLD.refresh_lease_until IS NULL
                        AND NEW.refresh_lock IS NOT NULL AND NEW.refresh_lease_until>clock_timestamp(),false)) THEN
  -- Explicit OAuth grants, unclassified credential/lease changes, and old
  -- writer paths never preserve an authorization epoch by assumption.
  NEW.procurement_generation:=gen_random_uuid();
 ELSE
  NEW.procurement_generation:=OLD.procurement_generation;
 END IF;
 RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS rotate_procurement_generation ON app.meli_store_connections;
CREATE TRIGGER rotate_procurement_generation BEFORE INSERT OR UPDATE ON app.meli_store_connections
 FOR EACH ROW EXECUTE FUNCTION app.rotate_procurement_generation();
COMMIT;
