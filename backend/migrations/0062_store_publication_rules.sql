-- Same account/store lifetime and locking as publication authorization.
ALTER TABLE app.meli_store_connections
    ADD COLUMN IF NOT EXISTS publication_rules jsonb NOT NULL DEFAULT '{}'::jsonb
        CHECK (jsonb_typeof(publication_rules) = 'object'),
    ADD COLUMN IF NOT EXISTS publication_rules_revision bigint NOT NULL DEFAULT 0
        CHECK (publication_rules_revision >= 0);
