-- WH-05 additive read-only responsibility projection. No historical inference.
ALTER TABLE app.meli_claim_notifications
    ADD COLUMN IF NOT EXISTS seller_mandatory boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS action_responsible text NOT NULL DEFAULT '' CHECK (action_responsible IN ('','seller','buyer','mediator')),
    ADD COLUMN IF NOT EXISTS detail_responsible_raw text NOT NULL DEFAULT '' CHECK (detail_responsible_raw IN ('','seller','buyer','mediator','respondent','complainant')),
    ADD COLUMN IF NOT EXISTS detail_due_at timestamptz,
    ADD COLUMN IF NOT EXISTS detail_due_state text NOT NULL DEFAULT 'unavailable' CHECK (detail_due_state IN ('unavailable','missing','null','invalid','valid')),
    ADD COLUMN IF NOT EXISTS detail_http_status integer NOT NULL DEFAULT 0 CHECK (detail_http_status=0 OR detail_http_status BETWEEN 100 AND 599),
    ADD COLUMN IF NOT EXISTS claim_evidence text NOT NULL DEFAULT 'unknown' CHECK (claim_evidence IN ('unknown','incomplete','conflict','verified')),
    ADD COLUMN IF NOT EXISTS claim_evidence_checked_at timestamptz;
