-- FIN-02A/02B: version the evidence without the local order image cache.
-- Run with the old API/Collector stopped; this is a forward evidence migration.
-- Keep all manual amounts, sources, timestamps, costs, and calculation proof.
-- A legacy hash is re-bound only when it matches the full current V1 payload
-- or the exact V1 payload with all image_url keys omitted (the original Go
-- order line uses omitempty). Already-stale financial evidence stays stale.
-- Never infer missing historical images or overwrite unrelated JSON members.
-- The explicit V2 domain tag makes repeated Apply a no-op.
WITH source AS MATERIALIZED (
    SELECT o.store_id, o.site_id, o.logistic_type, o.seller_id, o.order_id,
           c.seller_id AS merchant_id, o.status, o.pack_id, o.shipment_id,
           o.date_created, o.last_updated, o.currency_id, o.total_amount,
           o.order_items, o.billing_snapshot,
           o.expected_profit_confirmation, o.order_profit_confirmation,
           o.expected_profit_billing_estimate, o.expected_profit_billing_attempt,
           CASE WHEN jsonb_typeof(o.order_items) = 'array' THEN (
               SELECT COALESCE(jsonb_agg(
                   CASE WHEN jsonb_typeof(line.value) = 'object'
                        THEN line.value - 'image_url' ELSE line.value END
                   ORDER BY line.ordinality), '[]'::jsonb)
               FROM jsonb_array_elements(o.order_items) WITH ORDINALITY AS line(value, ordinality)
           ) ELSE o.order_items END AS financial_items
    FROM app.meli_orders o
    JOIN app.meli_store_connections c ON c.id = o.store_id
    WHERE o.expected_profit_confirmation IS NOT NULL
       OR o.order_profit_confirmation IS NOT NULL
       OR o.expected_profit_billing_estimate IS NOT NULL
       OR o.expected_profit_billing_attempt IS NOT NULL
    FOR UPDATE OF o
), proof AS MATERIALIZED (
    SELECT source.*,
           encode(sha256(convert_to(jsonb_build_array(
               store_id, merchant_id, site_id, logistic_type, seller_id, order_id, status,
               pack_id, shipment_id, extract(epoch FROM date_created), extract(epoch FROM last_updated),
               currency_id, total_amount, order_items,
               billing_snapshot->'shipment_id', (billing_snapshot->'preview')-'checked_at'
           )::text, 'UTF8')), 'hex') AS v1,
           encode(sha256(convert_to(jsonb_build_array(
               store_id, merchant_id, site_id, logistic_type, seller_id, order_id, status,
               pack_id, shipment_id, extract(epoch FROM date_created), extract(epoch FROM last_updated),
               currency_id, total_amount, financial_items,
               billing_snapshot->'shipment_id', (billing_snapshot->'preview')-'checked_at'
           )::text, 'UTF8')), 'hex') AS v1_without_images,
           encode(sha256(convert_to(jsonb_build_array(
               'finance-v2'::text, store_id, merchant_id, site_id, logistic_type, seller_id, order_id, status,
               pack_id, shipment_id, extract(epoch FROM date_created), extract(epoch FROM last_updated),
               currency_id, total_amount, financial_items,
               billing_snapshot->'shipment_id', (billing_snapshot->'preview')-'checked_at'
           )::text, 'UTF8')), 'hex') AS v2
    FROM source
)
UPDATE app.meli_orders o
SET expected_profit_confirmation = CASE
        WHEN p.expected_profit_confirmation->>'evidence' IN (p.v1, p.v1_without_images)
        THEN jsonb_set(p.expected_profit_confirmation, '{evidence}', to_jsonb(p.v2), false)
        ELSE p.expected_profit_confirmation END,
    order_profit_confirmation = CASE
        WHEN p.order_profit_confirmation->>'evidence' IN (p.v1, p.v1_without_images)
        THEN jsonb_set(p.order_profit_confirmation, '{evidence}', to_jsonb(p.v2), false)
        ELSE p.order_profit_confirmation END,
    expected_profit_billing_estimate = CASE
        WHEN p.expected_profit_billing_estimate->>'evidence' IN (p.v1, p.v1_without_images)
        THEN jsonb_set(p.expected_profit_billing_estimate, '{evidence}', to_jsonb(p.v2), false)
        ELSE p.expected_profit_billing_estimate END,
    expected_profit_billing_attempt = CASE
        WHEN p.expected_profit_billing_attempt->>'evidence' IN (p.v1, p.v1_without_images)
        THEN jsonb_set(p.expected_profit_billing_attempt, '{evidence}', to_jsonb(p.v2), false)
        ELSE p.expected_profit_billing_attempt END
FROM proof p
WHERE (o.store_id, o.site_id, o.logistic_type, o.seller_id, o.order_id) =
      (p.store_id, p.site_id, p.logistic_type, p.seller_id, p.order_id)
  AND (p.expected_profit_confirmation->>'evidence' IN (p.v1, p.v1_without_images)
       OR p.order_profit_confirmation->>'evidence' IN (p.v1, p.v1_without_images)
       OR p.expected_profit_billing_estimate->>'evidence' IN (p.v1, p.v1_without_images)
       OR p.expected_profit_billing_attempt->>'evidence' IN (p.v1, p.v1_without_images));
