-- name: ImportVariationFields :one
WITH choices AS (
 SELECT o.id AS option_id,x.id AS value_id
 FROM commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id
 WHERE o.product_id = @parent_id AND x.id=ANY(@value_ids::bigint[])
), complete AS (
 SELECT count(*)=cardinality(@value_ids::bigint[]) AND count(*) BETWEEN 1 AND 3
 AND count(*)=count(DISTINCT option_id) AND count(*)=(SELECT count(*) FROM commerce.product_options o WHERE o.product_id = @parent_id) AS valid
 FROM choices
), changed AS (
 UPDATE commerce.product_variants v SET sku = @sku::text,title = @title::text,status = @status::text,regular_price=nullif(@regular::text,'')::numeric,
 sale_price=nullif(@sale::text,'')::numeric,manage_stock = @managed::bool,stock_status = @stock_status::text,
 backorders = @backorders::text,updated_at=now(),version=v.version+1
 WHERE v.product_id = @parent_id AND v.id = @target_id::bigint AND (SELECT valid FROM complete) RETURNING v.id
), created AS (
 INSERT INTO commerce.product_variants(product_id,sku,title,status,regular_price,sale_price,manage_stock,stock_status,backorders)
 SELECT @parent_id,@sku::text,@title::text,@status::text,nullif(@regular::text,'')::numeric,nullif(@sale::text,'')::numeric,@managed::bool,@stock_status::text,@backorders::text WHERE @target_id::bigint=0 AND (SELECT valid FROM complete) AND (SELECT count(*) FROM commerce.product_variants v WHERE v.product_id = @parent_id)<2048 RETURNING id
), saved AS (
 SELECT id FROM changed UNION ALL SELECT id FROM created
), links AS (
 INSERT INTO commerce.variant_option_values(variant_id,option_id,option_value_id)
 SELECT v.id,c.option_id,c.value_id FROM saved v CROSS JOIN choices c
 ON CONFLICT(variant_id,option_id) DO UPDATE SET option_value_id=excluded.option_value_id
)
SELECT id FROM saved;

-- name: DraftImportedProduct :exec
UPDATE commerce.products SET status='draft',
 metadata=coalesce(metadata,'{}'::jsonb)||'{"admin_status":"draft"}'::jsonb,
 updated_at=now(),version=version+1
WHERE id= @product_id AND (status<>'draft' OR metadata->>'admin_status' IS DISTINCT FROM 'draft');

-- name: ImportedSpecificationKeys :many
SELECT id,key,name,(value_type='single_line_text_field' AND is_list)::boolean AS compatible
FROM commerce.native_field_definitions WHERE owner_type='product' AND namespace='custom';

-- name: ImportSpecifications :many
-- Only newly public definitions consume a position. A later source product
-- may reveal a hidden definition only if this job created it and it is untouched.
WITH attrs AS (
 SELECT a->>'key' AS key,a->>'name' AS name,(a->>'visible')::bool AS visible,a->'vals' AS vals,ord
 FROM jsonb_array_elements(@specs::jsonb) WITH ORDINALITY AS j(a,ord)
), defs AS (
 INSERT INTO commerce.native_field_definitions AS d(owner_type,namespace,key,name,value_type,is_list,public_read)
 SELECT 'product','custom',a.key,a.name,'single_line_text_field',true,a.visible FROM attrs a ORDER BY a.ord
 ON CONFLICT(owner_type,namespace,key) DO UPDATE SET public_read=true,revision=d.revision+1,updated_at=now()
 WHERE d.id=ANY(@pending::bigint[]) AND d.revision=1 AND excluded.public_read AND NOT d.public_read
   AND d.is_list AND d.value_type='single_line_text_field' AND lower(d.name)=lower(excluded.name)
 RETURNING d.id,d.revision
), doc AS (
INSERT INTO commerce.native_metafield_documents AS m(source_id,owner_type,owner_id,values_json)
SELECT (SELECT store_id FROM public.store_identity),'product',@product_id::bigint,
 jsonb_build_object('custom',jsonb_object_agg(a.key,a.vals)) FROM attrs a
ON CONFLICT(source_id,owner_type,owner_id) DO UPDATE
SET values_json=m.values_json || jsonb_build_object('custom',(excluded.values_json->'custom') || coalesce(m.values_json->'custom','{}')),
 revision=m.revision+1,updated_at=now()
)
SELECT id,revision FROM defs;

-- name: PositionImportedSpecifications :many
-- IDs follow first appearance, even if an initially hidden attribute
-- only becomes visible on a later page. Leave merchant edits untouched.
WITH current_job AS (
 SELECT d.id,d.revision FROM commerce.native_field_definitions d
 JOIN jsonb_each_text(@created::jsonb) j ON d.id=j.key::bigint AND d.revision=j.value::bigint
 WHERE d.owner_type='product' AND d.public_read
), ordered AS (
 SELECT c.id,c.revision, ((SELECT coalesce(max(f.position),0) FROM commerce.native_field_definitions f
                WHERE f.owner_type='product' AND NOT EXISTS (SELECT FROM current_job x WHERE x.id=f.id))
   + row_number() OVER (ORDER BY c.id))::int AS ordinal
 FROM current_job c
)
UPDATE commerce.native_field_definitions d SET position=o.ordinal,revision=d.revision+1,updated_at=now()
FROM ordered o WHERE d.id=o.id AND d.revision=o.revision AND d.position IS DISTINCT FROM o.ordinal
RETURNING d.id,d.revision;

-- name: SaveAttributeReceipts :exec
-- Each taxonomy term may supply different targets on different products.
WITH attrs AS (
 SELECT a->>'src' AS src,a->>'name' AS name,a->>'val' AS val,a->>'key' AS key FROM jsonb_array_elements(@refs::jsonb) a
), targets AS (
 SELECT a.src,'product_option_value' AS kind,x.id AS target
 FROM attrs a JOIN commerce.product_options o ON o.product_id= @product_id::bigint AND lower(o.name)=lower(a.name)
 JOIN commerce.product_option_values x ON x.option_id=o.id AND lower(x.name)=lower(a.val)
 WHERE a.key=''
 UNION ALL
 SELECT a.src,'metafield_value',commerce.translation_child_id(d.id,a.val)
 FROM attrs a JOIN commerce.native_field_definitions d ON d.owner_type='product' AND d.namespace='custom' AND d.key=a.key
 JOIN commerce.native_metafield_documents m ON m.owner_type='product' AND m.owner_id= @product_id::bigint
 AND m.values_json->'custom'->d.key ? a.val
)
INSERT INTO commerce.migrator_receipts(run_id,source_kind,source_id,target_type,target_id,content_digest)
SELECT DISTINCT @run_id::uuid,'woo',concat(t.src,':',@product_id::bigint),t.kind,t.target,sha256(convert_to(t.src,'UTF8'))
FROM targets t
ON CONFLICT(source_kind,source_id,target_type) DO UPDATE SET run_id=excluded.run_id,target_id=excluded.target_id,updated_at=now();

-- name: ImportedTermTargets :many
SELECT DISTINCT r.target_type,r.target_id FROM commerce.migrator_receipts r
WHERE r.source_kind='woo' AND starts_with(r.source_id,@prefix::text)
AND (
 (r.target_type='product_option_value' AND EXISTS (
   SELECT FROM commerce.product_option_values x WHERE x.id=r.target_id
 )) OR
 (r.target_type='metafield_value' AND EXISTS (
   -- The same term may be used privately first, then publicly on another
   -- product. Resolve visibility only once all products have been written.
   SELECT FROM commerce.native_field_definitions d
   JOIN commerce.native_metafield_documents m ON m.owner_type=d.owner_type
   WHERE d.owner_type='product' AND d.public_read AND d.namespace='custom'
   AND d.is_list AND d.value_type='single_line_text_field'
   AND m.source_id=(SELECT store_id FROM public.store_identity)
   AND commerce.translation_child_id(d.id,@source_value::text)=r.target_id
   AND m.values_json->d.namespace->d.key ? @source_value::text
 ))
);

-- name: ImportedOptionNames :many
SELECT id,name FROM commerce.product_options WHERE product_id= @product_id;

-- name: ImportedSpecificationNames :many
-- Only the keys allocated for this product can receive a WCML label.
SELECT d.id,d.key,d.name FROM commerce.native_field_definitions d
JOIN commerce.native_metafield_documents m ON m.owner_type=d.owner_type AND m.owner_id = @product_id::bigint
WHERE d.owner_type='product' AND d.namespace='custom' AND d.key=ANY(@keys::text[])
 AND m.source_id=(SELECT store_id FROM public.store_identity) AND m.values_json->'custom' ? d.key;
