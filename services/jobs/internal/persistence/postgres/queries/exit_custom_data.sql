-- name: ExitCustomDataPage :many
-- Scan one relation at a time using its tenant-leading primary key. IDs are
-- positive; the two-part command cursor starts before every valid operation.
SELECT page.id, page.op, page.key, page.fact FROM (
 (SELECT d.id, ''::text AS op, ''::text AS key,
   jsonb_build_object('id',d.id,'type',d.type,'name',d.name,'access',d.storefront_access,'revision',d.revision,
     'created',to_char(d.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),'updated',to_char(d.updated_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"')) AS fact
  FROM commerce.metaobject_definitions d WHERE @kind::text='definition' AND d.id > @after_id::bigint
  ORDER BY d.id LIMIT 32)
 UNION ALL
 (SELECT f.id, '', '', jsonb_build_object('id',f.id,'parent',f.definition_id,'key',f.key,'name',f.name,'type',f.value_type,'public',f.public,'required',f.required,
    'created',to_char(f.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
    'list',f.is_list,'filterable',f.filterable,'targets',ARRAY(SELECT a.target_definition_id FROM commerce.custom_reference_targets a WHERE a.field_id=f.id ORDER BY a.target_definition_id))
  FROM commerce.custom_field_definitions f WHERE @kind::text='field' AND f.id > @after_id::bigint
  ORDER BY f.id LIMIT 32)
 UNION ALL
 (SELECT e.id, '', '', jsonb_build_object('id',e.id,'parent',e.definition_id,'handle',e.handle,'status',e.status,'values',e.values_json,'revision',e.revision,
    'created',to_char(e.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),'updated',to_char(e.updated_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
    'deleted',to_char(e.deleted_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'))
  FROM commerce.metaobject_entries e WHERE @kind::text='entry' AND e.id > @after_id::bigint
  ORDER BY e.id LIMIT 32)
 UNION ALL
 (SELECT c.id,'','',to_jsonb(c)-'purchasing_catalog' FROM commerce.company_records c WHERE @kind::text='company' AND c.id> @after_id::bigint ORDER BY c.id LIMIT 32)
 UNION ALL
 (SELECT n.id, '', '',jsonb_build_object('copy_to_order',n.copy_to_order,'targets',n.targets,'choices',n.choices,'external_app_id',n.external_app_id,'merchant_editable',n.merchant_editable,'id',n.id,'owner',n.owner_type,'namespace',n.namespace,'key',n.key,'name',n.name,'type',n.value_type,'list',n.is_list,'filterable',n.filterable,'position',n.position,
    'created',to_char(n.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
      'public_read',n.public_read,'revision',n.revision,'updated',to_char(n.updated_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'))
  FROM commerce.native_field_definitions n WHERE NOT EXISTS (SELECT FROM external_apps a WHERE a.id=n.external_app_id AND a.purge_at<=now()) AND @kind::text='native_field' AND n.id > @after_id::bigint ORDER BY n.id LIMIT 32)
 UNION ALL
 (SELECT n.id, '', '',jsonb_build_object('id',n.id,'owner',n.owner_type,'owner_id',CASE WHEN n.owner_type='market' THEN n.owner_key ELSE n.owner_id::text END,'source',n.source_id,'revision',n.revision,'values',n.values_json-ARRAY(SELECT a.metafield_namespace FROM external_apps a WHERE a.purge_at<=now() AND a.metafield_namespace IS NOT NULL),
    'created',to_char(n.created_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),'updated',to_char(n.updated_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'))
  FROM commerce.native_metafield_documents n WHERE @kind::text='native_doc' AND n.id > @after_id::bigint ORDER BY n.id LIMIT 32)
 UNION ALL
 (SELECT 0::bigint, c.operation, c.idempotency_key, jsonb_build_object('op',c.operation,'key',c.idempotency_key,'digest',encode(c.request_digest,'hex'),'id',c.result_id,'revision',c.result_revision,'response',c.result_json,'expires',to_char(c.expires_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'))
  FROM commerce.custom_data_commands c WHERE @kind::text='command' AND c.expires_at > @cutoff::timestamptz
   AND (c.operation COLLATE "C",c.idempotency_key COLLATE "C") > (sqlc.arg(after_op)::text COLLATE "C",sqlc.arg(after_key)::text COLLATE "C")
  ORDER BY c.operation COLLATE "C",c.idempotency_key COLLATE "C" LIMIT 32)
) page ORDER BY page.id,page.op COLLATE "C",page.key COLLATE "C";
