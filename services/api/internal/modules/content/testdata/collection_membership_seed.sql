-- A catalog that exercises every way a product reaches a collection: listed
-- ids (numbers, strings, stored on the collection or only as manual rows),
-- excluded ids, every rule field, both match modes, disabled and empty rules,
-- several sources on one collection, and every sort order. Titles and creation
-- times repeat so position ties fall through to the product id.
INSERT INTO commerce.product_brands(id,name,slug) SELECT g,'Brand '||g,'brand-'||g FROM generate_series(1,6) g;
INSERT INTO commerce.product_tags(id,name,slug) SELECT g,'Tag '||g,'tag-'||g FROM generate_series(1,12) g;

INSERT INTO commerce.products(id,title,slug,status,online_store,product_kind,sku,regular_price,sale_price,
  manage_stock,stock_status,backorders,featured,vendor,product_type,images,metadata,created_at)
SELECT g,
  (ARRAY['Classic','premium','Organic','VINTAGE','Modern'])[1+g%5]||' '||(ARRAY['Hoodie','Jacket','Lamp','hoodie'])[1+(g/5)%4]||CASE WHEN g%7=0 THEN '' ELSE ' '||(g%40) END,
  'product-'||g,'active',true,CASE WHEN g%3=0 THEN 'simple' ELSE 'variable' END,
  CASE WHEN g%3=0 THEN 'P-'||g END,
  CASE WHEN g%29=0 THEN NULL ELSE (10+(g*37)%190)::numeric END,
  CASE WHEN g%4=0 THEN (5+(g*37)%190)::numeric WHEN g%9=0 THEN (400)::numeric END,
  g%6=0,(ARRAY['instock','outofstock','onbackorder','instock'])[1+g%4],'no',false,
  CASE WHEN g%11=0 THEN NULL ELSE 'Vendor '||(1+g%4) END,
  CASE WHEN g%13=0 THEN NULL ELSE (ARRAY['Apparel','Home','apparel'])[1+g%3] END,
  '[]','{}',timestamptz '2026-01-01'+((g%50)||' hours')::interval
FROM generate_series(1,240) g;

INSERT INTO commerce.product_variants(id,product_id,title,sku,regular_price,sale_price,manage_stock,stock_status,backorders,position,status)
SELECT 100000+p.id*10+i,p.id,'Variant '||i,'V-'||p.id||'-'||i,p.regular_price+i*20,
  CASE WHEN (p.id+i)%5=0 THEN p.regular_price+i*20-3 WHEN (p.id+i)%8=0 THEN p.regular_price+i*20+3 END,
  false,'instock','no',i,CASE WHEN (p.id+i)%6=0 THEN 'private' ELSE 'publish' END
FROM commerce.products p CROSS JOIN LATERAL generate_series(0,(p.id%4)-1) i WHERE p.product_kind='variable';

INSERT INTO commerce.product_tag_links(product_id,tag_id)
SELECT DISTINCT p.id,1+((p.id*k*31+k*k)%12) FROM commerce.products p CROSS JOIN generate_series(1,3) k WHERE p.id%10<>0;
INSERT INTO commerce.product_brand_links(product_id,brand_id) SELECT p.id,1+p.id%6 FROM commerce.products p WHERE p.id%8<>0;

INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list) VALUES
 ('product','custom','material','Material','single_line_text_field',false),
 ('product','custom','weight','Weight','number_integer',false),
 ('product','custom','ratio','Ratio','number_decimal',false),
 ('product','custom','is_new','New','boolean',false),
 ('product','custom','release','Release','date',false),
 ('product','custom','features','Features','single_line_text_field',true);
INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
SELECT (SELECT store_id FROM store_identity),'product',p.id,jsonb_strip_nulls(jsonb_build_object('custom',jsonb_build_object(
  'material',(ARRAY['Cotton','wool','Leather'])[1+p.id%3],
  'weight',CASE WHEN p.id%7<>0 THEN (100+(p.id*17)%900)::text END,
  'ratio',((p.id%10)::numeric/4)::text,
  'is_new',(p.id%5=0)::text,
  'release',to_char(date '2024-01-01'+(p.id*3)::int,'YYYY-MM-DD'),
  'features',jsonb_build_array((ARRAY['waterproof','recycled','vegan'])[1+p.id%3],(ARRAY['breathable','fair-trade'])[1+p.id%2]))))
FROM commerce.products p WHERE p.id%9<>0;

-- 1-6: listed products.
INSERT INTO commerce.collections(id,title,slug,mode,storefront_visible,sort_order,rules,sources) VALUES
 (1,'Listed numbers','c1','manual',true,'manual','null',
   jsonb_build_array(jsonb_build_object('product_ids',(SELECT jsonb_agg(g) FROM generate_series(1,240) g WHERE g%2=0),'rules',null))),
 (2,'Listed strings minus excluded','c2','manual',true,'title_desc','null',
   jsonb_build_array(jsonb_build_object('product_ids',(SELECT jsonb_agg(g::text) FROM generate_series(1,240) g WHERE g%3=0),
     'excluded_product_ids',(SELECT jsonb_agg(g) FROM generate_series(1,240) g WHERE g%12=0)))),
 (3,'Manual rows only','c3','manual',true,'newest','null','[]'),
 (4,'Manual rows, no sources','c4','manual',true,'oldest',NULL,NULL),
 (5,'Listed ids of which two name a product','c5','manual',true,'manual','null',
   '[{"product_ids":[7,"8","09",10.0,100000,7],"excluded_product_ids":null}]'),
 (6,'Nothing','c6','manual',true,'manual','null','[{"product_ids":[]}]');
INSERT INTO commerce.collection_products(collection_id,product_id,position,manual)
SELECT 3,g,1,true FROM generate_series(1,240) g WHERE g%5=0
UNION ALL SELECT 3,g,2,false FROM generate_series(1,240) g WHERE g%5=1 AND g<40
UNION ALL SELECT 4,g,NULL,true FROM generate_series(1,240) g WHERE g%17=0
UNION ALL SELECT 4,g,3,NULL FROM generate_series(1,240) g WHERE g%17=1
-- Rows a recompute has to drop or renumber.
UNION ALL SELECT 1,g,g,false FROM generate_series(1,240) g WHERE g%40=1
UNION ALL SELECT 6,g,1,true FROM generate_series(1,5) g;

-- 10-39: one rule each, stored on the collection (no sources).
INSERT INTO commerce.collections(id,title,slug,mode,storefront_visible,sort_order,sources,rules)
SELECT 9+ord,'Rule '||ord,'r'||ord,'automated',true,(ARRAY['manual','title','title_desc','newest','oldest'])[1+ord::int%5],
  CASE WHEN ord%2=0 THEN '[]'::jsonb END,jsonb_build_object('match','all','conditions',jsonb_build_array(c))
FROM jsonb_array_elements('[
 {"field":"title","operator":"contains","value":" Hoodie "},
 {"field":"title","operator":"not_contains","value":"lamp"},
 {"field":"title","operator":"eq","value":"classic hoodie"},
 {"field":"title","operator":"neq","value":"Classic Hoodie"},
 {"field":"vendor","operator":"eq","value":"vendor 2"},
 {"field":"vendor","operator":"neq","value":""},
 {"field":"product_type","operator":"eq","value":"APPAREL"},
 {"field":"product_type","operator":"neq","value":"home"},
 {"field":"stock_status","operator":"eq","value":"instock"},
 {"field":"stock_status","operator":"neq","value":"instock"},
 {"field":"stock_status","operator":"eq","value":"onbackorder"},
 {"field":"price","operator":"gt","value":"100"},
 {"field":"price","operator":"lt","value":"60.5"},
 {"field":"on_sale","operator":"is_true","value":""},
 {"field":"on_sale","operator":"is_false","value":""},
 {"field":"tag","operator":"eq","value":"tag 3"},
 {"field":"tag","operator":"neq","value":"Tag 4"},
 {"field":"brand","operator":"eq","value":"BRAND 2"},
 {"field":"brand","operator":"neq","value":"brand 2"},
 {"field":"metafield","metafield_key":"custom.material","operator":"eq","value":"Cotton"},
 {"field":"metafield","metafield_key":"custom.material","operator":"neq","value":"wool"},
 {"field":"metafield","metafield_key":"custom.material","operator":"starts_with","value":"Lea"},
 {"field":"metafield","metafield_key":"custom.material","operator":"contains","value":"o"},
 {"field":"metafield","metafield_key":"custom.weight","operator":"gt","value":"500"},
 {"field":"metafield","metafield_key":"custom.weight","operator":"lte","value":"300"},
 {"field":"metafield","metafield_key":"custom.ratio","operator":"eq","value":"1.5"},
 {"field":"metafield","metafield_key":"custom.is_new","operator":"eq","value":"true"},
 {"field":"metafield","metafield_key":"custom.release","operator":"before","value":"2024-12-01"},
 {"field":"metafield","metafield_key":"custom.release","operator":"after","value":"2025-06-01"},
 {"field":"metafield","metafield_key":"custom.features","operator":"contains","value":"vegan"},
 {"field":"metafield","metafield_key":"custom.missing","operator":"eq","value":"x"},
 {"field":"unknown","operator":"eq","value":"x"}
]'::jsonb) WITH ORDINALITY r(c,ord);

-- 50-59: combined rules and several sources.
INSERT INTO commerce.collections(id,title,slug,mode,storefront_visible,sort_order,rules,sources) VALUES
 (50,'All of','m50','automated',true,'title',
   '{"match":"all","conditions":[{"field":"tag","operator":"eq","value":"tag 3"},{"field":"price","operator":"gt","value":"40"},{"field":"stock_status","operator":"neq","value":"outofstock"}]}','[]'),
 (51,'Any of','m51','automated',true,'newest',
   '{"match":"any","conditions":[{"field":"brand","operator":"eq","value":"brand 1"},{"field":"on_sale","operator":"is_true","value":""},{"field":"metafield","metafield_key":"custom.weight","operator":"lt","value":"150"}]}','[]'),
 (52,'Disabled condition','m52','automated',true,'oldest',
   '{"match":"all","conditions":[{"field":"vendor","operator":"eq","value":"vendor 1"},{"field":"title","operator":"contains","value":"zzz","disabled":true}]}','[]'),
 (53,'Only disabled conditions','m53','automated',true,'manual',
   '{"match":"any","conditions":[{"field":"vendor","operator":"eq","value":"vendor 1","disabled":true}]}','[]'),
 (54,'No conditions','m54','automated',true,'manual','{"match":"all","conditions":[]}','[]'),
 (55,'Null conditions','m55','automated',true,'manual','{"match":"all","conditions":null}','[]'),
 (56,'Listed and ruled in one source','m56','automated',true,'title_desc','null',
   jsonb_build_array(jsonb_build_object('product_ids',(SELECT jsonb_agg(g) FROM generate_series(1,240) g WHERE g%10=0),
     'excluded_product_ids',(SELECT jsonb_agg(g) FROM generate_series(1,240) g WHERE g%15=0),
     'rules','{"match":"all","conditions":[{"field":"product_type","operator":"eq","value":"home"}]}'::jsonb))),
 (57,'Two sources, one excludes what the other lists','m57','automated',true,'newest','{"match":"all","conditions":[{"field":"vendor","operator":"eq","value":"ignored when sources exist"}]}',
   jsonb_build_array(
     jsonb_build_object('product_ids',(SELECT jsonb_agg(g) FROM generate_series(1,240) g WHERE g%6=0),'excluded_product_ids','[]'::jsonb),
     jsonb_build_object('rules','{"match":"any","conditions":[{"field":"tag","operator":"eq","value":"tag 5"},{"field":"stock_status","operator":"eq","value":"outofstock"}]}'::jsonb,
       'excluded_product_ids',(SELECT jsonb_agg(g::text) FROM generate_series(1,240) g WHERE g%4=0)),
     jsonb_build_object('rules',null,'product_ids',null))),
 (58,'Rule source with stale rows','m58','automated',true,'title',NULL,
   '[{"rules":{"match":"all","conditions":[{"field":"price","operator":"lt","value":"30"}]}}]'),
 (59,'Any with a disabled and an unknown field','m59','automated',true,'oldest',
   '{"match":"any","conditions":[{"field":"unknown","operator":"eq","value":"x"},{"field":"vendor","operator":"eq","value":"vendor 3"},{"field":"tag","operator":"eq","value":"tag 1","disabled":true}]}','[]');
INSERT INTO commerce.collection_products(collection_id,product_id,position,manual)
SELECT 58,g,1,false FROM generate_series(1,240) g WHERE g%3=0
UNION ALL SELECT 56,g,5,false FROM generate_series(1,240) g WHERE g%10=0
UNION ALL SELECT 50,g,g,true FROM generate_series(1,20) g;
