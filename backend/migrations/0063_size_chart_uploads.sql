-- Reserve a seller's unique chart name before the non-replayable create.
CREATE TABLE IF NOT EXISTS app.size_chart_uploads (
    owner_user_id uuid NOT NULL,
    store_id uuid NOT NULL,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
    submitted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_user_id, store_id, name),
    FOREIGN KEY (store_id, owner_user_id)
        REFERENCES app.meli_store_connections(id, owner_user_id) ON DELETE CASCADE
);
ALTER TABLE app.size_chart_uploads ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.size_chart_uploads FROM PUBLIC;
