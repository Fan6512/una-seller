-- One-time FIN-02A clean break: every pre-v3 Billing attempt and estimate is
-- derived/re-fetchable, including successful done and unfinished pending /
-- billing_read states as well as review / estimate_gate_rejected. Do not
-- translate legacy states or keep runtime compatibility for old estimates.
-- Preserve algorithm-3 and future numeric versions when this migration is
-- explicitly re-applied. Manual confirmations, FIN-02B actual settlement,
-- purchase cost, packing cost, and fixed FX are stored in separate columns.
UPDATE app.meli_orders
SET expected_profit_billing_attempt = NULL,
    expected_profit_billing_estimate = NULL
WHERE (expected_profit_billing_attempt IS NOT NULL
       OR expected_profit_billing_estimate IS NOT NULL)
  AND (
      jsonb_typeof(expected_profit_billing_attempt) IS DISTINCT FROM 'object'
      OR expected_profit_billing_attempt->>'algorithm' IS NULL
      OR expected_profit_billing_attempt->>'algorithm' IN ('0', '1', '2')
      OR expected_profit_billing_attempt->>'algorithm' !~ '^[0-9]+$'
  );
