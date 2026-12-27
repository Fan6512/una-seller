-- This fixture is only for the isolated, pre-0060 rehearsal DB.
DO $$ BEGIN
 IF current_database() <> 'synthetic_0059' OR EXISTS(SELECT FROM information_schema.columns WHERE table_schema='app' AND
 ((table_name='own_products' AND column_name='product_number') OR (table_name='meli_store_connections' AND column_name='unbound_at'))) THEN
   RAISE EXCEPTION 'expected a dedicated 0059 rehearsal database';
 END IF;
END $$;
INSERT INTO app.users(id) VALUES ('11111111-1111-4111-8111-111111111111');
INSERT INTO app.meli_store_connections(id,owner_user_id,seller_id,nickname,status,access_token_ciphertext,refresh_token_ciphertext,
 access_token_expires_at,marketplaces,marketplaces_status,operations_enabled,messages_enabled,read_only_protection,publication_enabled)
SELECT x.id,'11111111-1111-4111-8111-111111111111',x.parent,'Synthetic '||x.parent,'connected',decode('0001','hex'),decode('0002','hex'),
 now()+interval '1 day',jsonb_build_array(jsonb_build_object('site_id','MLB','user_id',x.child,'logistic_type','remote')),'verified',true,true,false,true
FROM (VALUES ('77777777-7777-4777-8777-777777777777'::uuid,'71001','71011'),('88888888-8888-4888-8888-888888888888'::uuid,'72001','72011')) x(id,parent,child);
INSERT INTO app.own_products(id,owner_user_id,source_platform,source_site,source_url,source_title,title)
VALUES ('66666666-6666-4666-8666-666666666666','11111111-1111-4111-8111-111111111111','amazon','US','https://example.invalid/joint','Synthetic','Historical product');
INSERT INTO app.cbt_publication_attempts(request_id,owner_user_id,own_product_id,store_id,product_revision,site_id,logistic_type,
 parent_seller_id,site_seller_id,title_mode,site_family_name,payload,payload_sha256,state)
VALUES ('99999999-9999-4999-8999-999999999999','11111111-1111-4111-8111-111111111111','66666666-6666-4666-8666-666666666666',
 '77777777-7777-4777-8777-777777777777',1,'MLB','remote','71001','71011','platform_auto','family',decode('7b7d','hex'),decode(repeat('00',32),'hex'),'success');

INSERT INTO app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,order_items)
VALUES ('77777777-7777-4777-8777-777777777777','MLB','remote','71011','91001','paid','USD',41,'2026-01-01T03:00:00Z','2026-01-01T04:00:00Z','[{"item_id":"MLB1","quantity":1,"unit_price":41,"currency_id":"USD"}]'),
 ('88888888-8888-4888-8888-888888888888','MLB','remote','72011','92001','paid','USD',17,'2026-01-01T03:00:00Z','2026-01-01T04:00:00Z','[{"item_id":"MLB2","quantity":1,"unit_price":17,"currency_id":"USD"}]');
