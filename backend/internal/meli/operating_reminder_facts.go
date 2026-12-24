package meli

// OperatingReminderFactsSQL reads only the existing local business projections.
// The caller locks and scopes the selected connected stores by owner before
// invoking it. Every row is independently fenced by current market identity.
// No customer content, platform request or operational mutation is needed.
const OperatingReminderFactsSQL = `WITH stores AS (
 SELECT id,owner_user_id,seller_id,marketplaces,messages_enabled
 FROM app.meli_store_connections
 WHERE owner_user_id=$1::uuid AND id::text=ANY($2::text[])
 AND operations_enabled AND status='connected' AND marketplaces_status='verified'
), markets AS (
 SELECT DISTINCT c.id,c.owner_user_id,c.seller_id parent_id,c.messages_enabled,
 m->>'site_id' site,m->>'user_id' child,m->>'logistic_type' logistic
 FROM stores c CROSS JOIN LATERAL jsonb_array_elements(c.marketplaces) m
), facts AS (
 SELECT n.store_id::text store_id,n.site_id site,n.seller_id seller,'' logistic,'question' kind,n.resource_id resource,
 n.created_at started,NULL::timestamptz due
 FROM app.meli_customer_notifications n
 WHERE NOT $8::boolean AND n.owner_user_id=$1::uuid AND n.topic='marketplace_questions' AND n.status='UNANSWERED'
 AND n.checked_at >= now()-interval '48 hours'
 AND n.created_at <= now()-make_interval(hours=>$3::int)
 AND EXISTS(SELECT 1 FROM markets m WHERE m.id=n.store_id AND m.parent_id=n.parent_seller_id AND m.site=n.site_id AND m.child=n.seller_id AND m.messages_enabled)
 UNION ALL
 SELECT n.store_id::text,n.site_id,n.seller_id,'','message',n.related_id,n.last_incoming,NULL::timestamptz
 FROM (` + operationsMessageConversationsSQL + `) n
 WHERE NOT $8::boolean AND ` + operationsMessagePendingSQL + ` AND n.last_incoming<=now()-make_interval(hours=>$4::int)
 AND EXISTS(SELECT 1 FROM markets m WHERE m.id=n.store_id AND m.parent_id=n.parent_seller_id AND m.site=n.site_id AND m.child=n.seller_id AND m.messages_enabled)
 AND EXISTS(SELECT 1 FROM app.meli_customer_notifications x WHERE x.owner_user_id=n.owner_user_id
 AND x.store_id=n.store_id AND x.parent_seller_id=n.parent_seller_id AND x.site_id=n.site_id AND x.seller_id=n.seller_id
 AND x.topic='marketplace_messages' AND x.related_id=n.related_id AND x.checked_at>=now()-interval '48 hours'
 AND EXISTS(SELECT 1 FROM app.meli_after_sales_unread_hints h WHERE h.owner_user_id=x.owner_user_id AND h.store_id=x.store_id
 AND h.parent_seller_id=x.parent_seller_id AND h.site_id=x.site_id AND h.seller_id=x.seller_id AND h.pack_id=x.related_id
 AND h.handled_at >= h.observed_at AND h.handled_at=x.checked_at))
 UNION ALL
 SELECT n.store_id::text,n.site_id,n.seller_id,'','claim',n.claim_id,n.last_updated,` + claimDueSQL + `
 FROM app.meli_claim_notifications n WHERE n.owner_user_id=$1::uuid AND ` + claimPendingSQL + `
 AND n.checked_at>=now()-interval '48 hours'
 AND ((NOT $8::boolean AND n.last_updated<=now()-make_interval(hours=>$5::int)) OR ` + claimDueSQL + `<=now()+make_interval(hours=>$6::int))
 AND EXISTS(SELECT 1 FROM markets m WHERE m.id=n.store_id AND m.parent_id=n.parent_seller_id AND m.site=n.site_id AND m.child=n.seller_id)
 UNION ALL
 SELECT o.store_id::text,o.site_id,o.seller_id,o.logistic_type,'dispatch',o.order_id,o.date_created,sla.expected_date
 FROM app.meli_orders o JOIN app.meli_order_dispatch_sla sla USING(store_id,site_id,logistic_type,seller_id,order_id)
 WHERE sla.shipment_id=o.shipment_id AND sla.sla_status IN ('on_time','early','delayed') AND sla.checked_at>=now()-interval '48 hours'
 AND o.updated_at>=now()-interval '48 hours' AND (` + orderFulfillmentStatusSQL + `) IN ('awaiting_dispatch','label_printed')
 AND sla.expected_date<=now()+make_interval(hours=>$7::int)
 AND EXISTS(SELECT 1 FROM markets m WHERE m.id=o.store_id AND m.site=o.site_id AND m.child=o.seller_id AND m.logistic=o.logistic_type)
)
SELECT store_id,site,seller,logistic,kind,resource,started,due FROM facts ORDER BY due NULLS LAST,store_id,site,seller,logistic,kind,resource LIMIT 1000`
