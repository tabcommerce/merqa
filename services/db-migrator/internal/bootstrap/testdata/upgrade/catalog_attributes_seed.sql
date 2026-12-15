INSERT INTO public.store_identity(store_id) VALUES('aaaaaaaa-0000-0000-0000-000000000001') ON CONFLICT DO NOTHING;
INSERT INTO commerce.products(id,title,slug,product_kind,status,attributes) VALUES
 (500,'Shirt','shirt-fixture','variable','active','[{"name":"Color","variation":false},{"name":"Material","visible":false}]'),
 (501,'Scarf','scarf-fixture','simple','draft','[{"name":"material","options":["Silk"]},{"name":"面料","options":["Cotton"]}]');
INSERT INTO commerce.product_options(id,product_id,name,position,values) VALUES
 (600,500,'Color',1,'["Red","RED"]'),(599,500,'color',2,'["Blue"]'),(602,500,'Material',4,'["Silk"]'),
 (603,500,'',3,'["L"]');
INSERT INTO commerce.product_variants(id,product_id,option_values) VALUES
 (700,500,'[{"name":"color","option":"Green"},{"name":"","option":"L"}]'),
 (701,500,'[{"name":"Color","option":"Red"}]');
INSERT INTO commerce.translation_fields
 SELECT i.store_id,'attribute_term',commerce.translation_child_id(o.id,o.value),'','fr_FR','title',o.fr,repeat('a',64),gen_random_uuid()
 FROM public.store_identity i CROSS JOIN (VALUES(600,'Red','Rouge'),(602,'Silk','Soie'),(603,'gone','gone')) o(id,value,fr);
INSERT INTO commerce.store_settings(checkout_settings)
 VALUES('{"discovery":{"filters":[{"key":"standard:price"},{"key":"attribute:pa_color"},{"key":"attribute:pa_missing"}]}}');
INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(502,'Legacy','legacy-four-axes','variable','draft');
INSERT INTO commerce.product_options(product_id,name,position,values)
 SELECT 502,'Axis '||i,i,'["One"]' FROM generate_series(1,4) i;
INSERT INTO commerce.product_variants(product_id,option_values)
 SELECT 502,jsonb_object_agg('Axis '||i,'One') FROM generate_series(1,4) i;
INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list)
 VALUES ('product','custom','taken','Taken','boolean',false),('product','custom','saved','Saved','single_line_text_field',true);
INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
 SELECT store_id,'product',501,'{"custom":{"saved":["Merchant value"]}}' FROM public.store_identity;
INSERT INTO commerce.product_options(product_id,name,position,values)
 VALUES(501,'Saved',4,'["Imported value"]'),(501,'Taken',5,'["Collision"]'),(501,'123',6,'["Prefix"]');
INSERT INTO public.migrator_runs(module,source_plugin,source_id,id,state,sealed_key,source_url,cursor)
 VALUES('session','woo',gen_random_uuid(),gen_random_uuid(),'connected','x','https://shop.example','{"state":"queued","source_categories":[]}');
INSERT INTO commerce.product_options(id,product_id,name,position,values) VALUES(605,501,'material',1,'["Silk"]');
UPDATE commerce.translation_fields SET revision='00000000-0000-4000-8000-000000000001' WHERE object_type='attribute_term';
INSERT INTO commerce.translation_fields
 SELECT store_id,'attribute_term',commerce.translation_child_id(605,'Silk'),'','fr_FR','title','Soie récente',repeat('b',64),'ffffffff-ffff-4fff-8fff-ffffffffffff' FROM public.store_identity;
