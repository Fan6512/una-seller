-- One-time FIN-02A reset: all pre-v3 Billing attempts and estimates are
-- derived/re-fetchable. Clear only those old cache columns; never touch manual
-- expected-net confirmation, FIN-02B actual-net confirmation, or user costs.
-- Safe when migrations are explicitly re-applied: algorithm-3 and future
-- versions are not matched.
UPDATE app.meli_orders
SET expected_profit_billing_attempt = NULL,
    expected_profit_billing_estimate = NULL
WHERE jsonb_typeof(expected_profit_billing_attempt) = 'object'
  AND (
      expected_profit_billing_attempt->>'algorithm' IS NULL
      OR expected_profit_billing_attempt->>'algorithm' IN ('1', '2')
  );
