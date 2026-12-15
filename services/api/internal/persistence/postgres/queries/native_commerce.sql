-- name: GetCheckoutFieldSettings :one
SELECT coalesce(checkout_settings -> 'checkout_fields', '{}'::jsonb)::jsonb AS config
FROM commerce.store_settings;

-- name: SaveCheckoutFieldSettings :one
INSERT INTO commerce.store_settings AS s (checkout_settings)
VALUES (jsonb_build_object('checkout_fields', sqlc.arg(layout)::jsonb))
ON CONFLICT (singleton) DO UPDATE SET
    checkout_settings = jsonb_set(coalesce(s.checkout_settings, '{}'::jsonb), '{checkout_fields}',
        coalesce(s.checkout_settings -> 'checkout_fields', '{}'::jsonb) || sqlc.arg(layout)::jsonb),
    version = s.version + 1, updated_at = now()
RETURNING (checkout_settings -> 'checkout_fields')::jsonb AS config;

-- name: InitNativeSettings :exec
INSERT INTO commerce.store_settings(singleton) VALUES (true) ON CONFLICT(singleton) DO NOTHING;

-- name: LockNativeSettings :one
SELECT version FROM commerce.store_settings  FOR UPDATE;

-- name: ReadNativeSettings :one
SELECT jsonb_strip_nulls(to_jsonb(s) - 'checkout_settings')::jsonb AS fields,
       coalesce(s.checkout_settings-> @group_name::text,'{}'::jsonb)::jsonb AS extras,
       s.id,s.version
FROM commerce.store_settings s;

-- name: CurrencyHasCustomMarket :one
SELECT EXISTS (SELECT FROM store_markets s CROSS JOIN LATERAL jsonb_array_elements(s.markets) m
 WHERE m->'primary' IS DISTINCT FROM 'true'::jsonb
 AND (coalesce(m#>>'{inheritance,currency}','custom')='custom' OR coalesce(m#>>'{inheritance,catalogs}','custom')='custom'));

-- name: WriteNativeSettings :execrows
WITH config AS (
 SELECT jsonb_populate_record(s,@fields::jsonb) AS v FROM commerce.store_settings s
)
UPDATE commerce.store_settings s SET currency=(c.v).currency,price_decimals=(c.v).price_decimals,weight_unit=(c.v).weight_unit,dimension_unit=(c.v).dimension_unit,
 base_address=(c.v).base_address,base_city=(c.v).base_city,base_postcode=(c.v).base_postcode,base_country=(c.v).base_country,base_state=(c.v).base_state,
 prices_include_tax=(c.v).prices_include_tax,tax_based_on=(c.v).tax_based_on,shipping_tax_class=(c.v).shipping_tax_class,
 hold_stock_minutes=(c.v).hold_stock_minutes,low_stock_threshold=(c.v).low_stock_threshold,manage_stock_enabled=(c.v).manage_stock_enabled,
 checkout_settings=jsonb_set(coalesce(s.checkout_settings,'{}'::jsonb),ARRAY[@group_name::text],coalesce(s.checkout_settings-> @group_name,'{}'::jsonb)|| @extras::jsonb),
 version=s.version+1,updated_at=now()
FROM config c WHERE s.version= @expected_version;

-- name: ReadNativeTaxRates :one
SELECT coalesce(jsonb_agg(jsonb_build_object('id',id,'country',coalesce(country_code,''),'state',coalesce(state_code,''),
 'postcodes',string_to_array(coalesce(postcode_pattern,''),';'),'cities',string_to_array(coalesce(city_pattern,''),';'),
 'class',coalesce(tax_class,''),'name',coalesce(name,''),'rate',trim_scale(coalesce(rate,0))::text,'priority',coalesce(priority,1),
 'compound',coalesce(compound,false),'shipping',coalesce(shipping,false)) ORDER BY position,id),'[]'::jsonb)::jsonb AS rates
FROM commerce.tax_rates;

-- name: WriteNativeTaxRates :one
WITH items AS (
 SELECT (x.item->>'id')::bigint AS id,
 (x.item->>'country')::text AS country,
 (x.item->>'state')::text AS state,
 ARRAY(SELECT jsonb_array_elements_text(x.item->'postcodes')) AS postcodes,
 ARRAY(SELECT jsonb_array_elements_text(x.item->'cities')) AS cities,
 (x.item->>'class')::text AS class,
 (x.item->>'name')::text AS name,
 (x.item->>'rate')::numeric AS rate,
 (x.item->>'priority')::int AS priority,
 (x.item->>'compound')::boolean AS compound,
 (x.item->>'shipping')::boolean AS shipping,x.pos::int AS position FROM jsonb_array_elements(@rates::jsonb) WITH ORDINALITY AS x(item,pos)
), updated AS (
 UPDATE commerce.tax_rates t SET country_code=i.country,state_code=i.state,postcode_pattern=array_to_string(i.postcodes,';'),
 city_pattern=array_to_string(i.cities,';'),tax_class=i.class,name=i.name,rate=i.rate,priority=i.priority,compound=i.compound,shipping=i.shipping,
 position=i.position,version=t.version+1,updated_at=now() FROM items i WHERE t.id=i.id RETURNING t.id
), inserted AS (
 INSERT INTO commerce.tax_rates(country_code,state_code,postcode_pattern,city_pattern,tax_class,name,rate,priority,compound,shipping,position)
 SELECT i.country,i.state,array_to_string(i.postcodes,';'),array_to_string(i.cities,';'),i.class,i.name,i.rate,i.priority,i.compound,i.shipping,i.position
 FROM items i WHERE i.id=0 RETURNING id
), removed AS (
 DELETE FROM commerce.tax_rates t WHERE NOT EXISTS (SELECT FROM items i WHERE i.id=t.id)
)
SELECT ((SELECT count(*) FROM updated)+(SELECT count(*) FROM inserted))::bigint AS saved;

-- name: CommercePolicyPages :many
SELECT id,title,status FROM commerce.content_entries WHERE kind='page' ORDER BY title,id;

-- name: CommerceBrandImages :many
SELECT id,url FROM commerce.media_files WHERE id=ANY(@ids::bigint[]) AND mime_type IN ('image/jpeg','image/webp','image/png','image/gif');

-- name: NativeTimeZones :many
SELECT name::text FROM pg_catalog.pg_timezone_names ORDER BY name;
