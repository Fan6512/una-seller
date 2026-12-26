-- The empty ID denotes a manual tracking-only purchase, never a synthetic 1688 ID.
-- Preserve the existing order key, cost column, ACL and RLS. Swap checks atomically.
DO $migration$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'app.meli_order_purchases'::regclass
      AND conname = 'purchase_manual_tracking_v2' AND convalidated AND contype = 'c'
  ) THEN
    ALTER TABLE app.meli_order_purchases
      DROP CONSTRAINT meli_order_purchases_purchase_order_id_check,
      ADD CONSTRAINT purchase_manual_tracking_v2 CHECK (
        purchase_order_id ~ '^[0-9]{8,40}$'
        OR (purchase_order_id = '' AND cost_source = 'manual'
            AND purchase_tracking_number ~ '^[A-Za-z0-9][A-Za-z0-9_/-]{2,79}$'
            AND cost_cny IS NOT NULL AND cost_cny < 'NaN'::numeric)
      );
  END IF;
END
$migration$;
