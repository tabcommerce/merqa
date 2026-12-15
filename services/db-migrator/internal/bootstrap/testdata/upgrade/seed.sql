INSERT INTO commerce.products(id,title,slug,status,product_kind,stock_status,manage_stock) VALUES (812,'Tea','tea','active','simple','instock',false);
INSERT INTO commerce.orders(id) VALUES (813);
INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES (814,'Voucher','code','active',now(),'{"version":1}');
INSERT INTO public.klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES (decode('aa441e','hex'),'fixture',true,now());
INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor)
VALUES (gen_random_uuid(),'fixture','c',1,1,'stripe','test','m',1,'p','EUR',100);
