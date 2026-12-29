-- name: RestoreCustomFacts :one
WITH facts AS (
 SELECT obj->>'kind' AS kind, obj->'fact' AS f FROM jsonb_array_elements(@batch::jsonb) AS b(obj)
), defs AS (
 INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access,revision,created_at,updated_at)
 SELECT (f->>'id')::bigint,f->>'type',f->>'name',f->>'access',(f->>'revision')::bigint,coalesce((f->>'created')::timestamptz,@cutoff::timestamptz),coalesce((f->>'updated')::timestamptz,@cutoff::timestamptz) FROM facts WHERE kind='definition' RETURNING id
), fields AS (
 INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public,required,is_list,filterable,created_at)
 SELECT (f->>'id')::bigint,(f->>'parent')::bigint,f->>'key',f->>'name',f->>'type',(f->>'public')::boolean,(f->>'required')::boolean,(f->>'list')::boolean,(f->>'filterable')::boolean,coalesce((f->>'created')::timestamptz,@cutoff::timestamptz) FROM facts WHERE kind='field' RETURNING id
), targets AS (
 INSERT INTO commerce.custom_reference_targets(field_id,target_definition_id)
 SELECT (f->>'id')::bigint,t.id::bigint FROM facts CROSS JOIN LATERAL jsonb_array_elements_text(f->'targets') t(id) WHERE kind='field'
), entries AS (
 INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,values_json,revision,deleted_at,created_at,updated_at)
 SELECT (f->>'id')::bigint,(f->>'parent')::bigint,f->>'handle',f->>'status',f->'values',(f->>'revision')::bigint,(f->>'deleted')::timestamptz,coalesce((f->>'created')::timestamptz,@cutoff::timestamptz),coalesce((f->>'updated')::timestamptz,@cutoff::timestamptz) FROM facts WHERE kind='entry' RETURNING id
), companies AS (
 INSERT INTO commerce.company_records(purchasing,id,parent_id,name,revision,external_id,note,main_contact_id,tax_id,billing_address)
 SELECT f->'purchasing',(f->>'id')::bigint,(f->>'parent_id')::bigint,f->>'name',(f->>'revision')::bigint,
  coalesce(f->>'external_id',''),coalesce(f->>'note',''),(f->>'main_contact_id')::bigint,
  coalesce(f->>'tax_id',''),coalesce(f->'billing_address','{}') FROM facts WHERE kind='company' RETURNING id
), native_fields AS (
 INSERT INTO commerce.native_field_definitions(copy_to_order,targets,choices,external_app_id,merchant_editable,id,owner_type,namespace,key,name,value_type,is_list,created_at,filterable,position,public_read,revision,updated_at)
 SELECT (f->>'copy_to_order')::boolean,ARRAY(SELECT jsonb_array_elements_text(f->'targets')::bigint),ARRAY(SELECT jsonb_array_elements_text(f->'choices')),(f->>'external_app_id')::uuid,(f->>'merchant_editable')::boolean,(f->>'id')::bigint,f->>'owner',f->>'namespace',f->>'key',f->>'name',f->>'type',(f->>'list')::boolean,(f->>'created')::timestamptz,
  (f->>'filterable')::boolean,(f->>'position')::integer,(f->>'public_read')::boolean,(f->>'revision')::bigint,(f->>'updated')::timestamptz
 FROM facts WHERE kind='native_field' RETURNING id
), native_docs AS (
 INSERT INTO commerce.native_metafield_documents(id,owner_type,owner_id,owner_key,source_id,revision,values_json,created_at,updated_at)
 SELECT (f->>'id')::bigint,f->>'owner',CASE WHEN f->>'owner'<>'market' THEN (f->>'owner_id')::bigint END,CASE WHEN f->>'owner'='market' THEN f->>'owner_id' END,(f->>'source')::uuid,(f->>'revision')::bigint,f->'values',(f->>'created')::timestamptz,(f->>'updated')::timestamptz FROM facts WHERE kind='native_doc' RETURNING id
), commands AS (
 INSERT INTO commerce.custom_data_commands(operation,idempotency_key,request_digest,result_id,result_revision,expires_at,result_json)
 SELECT f->>'op',f->>'key',decode(f->>'digest','hex'),(f->>'id')::bigint,(f->>'revision')::bigint,(f->>'expires')::timestamptz,NULLIF(f->'response','null'::jsonb) FROM facts
 WHERE kind='command' AND (f->>'expires')::timestamptz > @cutoff::timestamptz AND (
  ((f->>'id')::bigint>0 AND (f->>'revision')::bigint>0) OR
  -- A customer erasure marker reserves the key without restoring an erased fact.
  (f->>'op'='metafields.patch' AND f->>'id'='0' AND f->>'revision'='0' AND f->'response'='null'::jsonb AND f->>'digest'=repeat('00',32))
 ) RETURNING result_id
)
SELECT ((SELECT count(*) FROM defs)+(SELECT count(*) FROM fields)+(SELECT count(*) FROM entries)+(SELECT count(*) FROM companies)+(SELECT count(*) FROM native_fields)+(SELECT count(*) FROM native_docs)+(SELECT count(*) FROM commands))::bigint;

-- name: RebuildCustomEdges :exec
-- Resolve only after all entries exist, including forward references and cycles.
-- Missing or deleted targets produce NULL and fail the NOT NULL constraint.
INSERT INTO commerce.custom_reference_edges(definition_id,entry_id,field_id,position,target_definition_id,target_id)
SELECT e.definition_id,e.id,f.id,ref.ord-1,t.definition_id,t.id
FROM commerce.metaobject_entries e JOIN commerce.custom_field_definitions f USING (definition_id)
CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN f.value_type NOT IN ('metaobject_reference','mixed_reference') THEN '[]'::jsonb
 WHEN f.is_list THEN e.values_json->f.key ELSE jsonb_build_array(e.values_json->f.key) END) WITH ORDINALITY ref(val,ord)
LEFT JOIN commerce.metaobject_entries t ON t.id=(ref.val->>'id')::bigint AND t.deleted_at IS NULL AND ref.val=jsonb_build_object('kind','metaobject','id',t.id::text)
WHERE e.deleted_at IS NULL AND e.values_json ? f.key AND f.value_type IN ('metaobject_reference','mixed_reference');

-- name: RebuildCustomTextIndex :exec
INSERT INTO commerce.custom_text_index(definition_id,entry_id,field_id,value,unique_id)
SELECT e.definition_id,e.id,f.id,e.values_json->>f.key,f.value_type='id'
FROM commerce.metaobject_entries e JOIN commerce.custom_field_definitions f USING(definition_id)
WHERE e.deleted_at IS NULL AND (f.filterable OR f.value_type='id') AND jsonb_typeof(e.values_json->f.key)='string';

-- name: RestoreCustomUsage :exec
INSERT INTO commerce.extension_usage AS u(used_rows,used_bytes) VALUES(@used_rows,@used_bytes)
ON CONFLICT (singleton) DO UPDATE SET used_rows=u.used_rows+excluded.used_rows,used_bytes=u.used_bytes+excluded.used_bytes;

-- name: AdvanceCustomIdentitySequences :exec
-- Offline only, after verifying all members in the empty target. setval is
-- strict: an absent family leaves its fresh sequence untouched.
SELECT setval('commerce.discounts_id_seq',(SELECT max(r.id) FROM commerce.discounts r)),
 setval('commerce.discount_codes_id_seq',(SELECT max(id) FROM commerce.discount_codes)),
 setval('commerce.discount_redemptions_id_seq',(SELECT max(r.id) FROM commerce.discount_redemptions r)),
 setval('commerce.company_records_id_seq',(SELECT max(c.id) FROM commerce.company_records c)),
 setval('commerce.metaobject_definitions_id_seq',(SELECT max(d.id) FROM commerce.metaobject_definitions d)),
 setval('commerce.custom_field_definitions_id_seq',greatest((SELECT max(f.id) FROM commerce.custom_field_definitions f),(SELECT max(n.id) FROM commerce.native_field_definitions n))),
 setval('commerce.native_metafield_documents_id_seq',(SELECT max(n.id) FROM commerce.native_metafield_documents n)),
 setval('commerce.metaobject_entries_id_seq',(SELECT max(e.id) FROM commerce.metaobject_entries e));

-- name: RebuildMetafieldFilters :exec
SELECT commerce.rebuild_metafield_filter_values();
