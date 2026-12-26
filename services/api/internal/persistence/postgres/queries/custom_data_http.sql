-- Until definition deletion is supported, each create contributes revision 1
-- and every schema mutation increments one definition in the store graph lock.
-- name: CustomSchemaRevision :one
SELECT (coalesce(sum(d.revision),0)+coalesce((SELECT sum(f.revision) FROM commerce.native_field_definitions f),0))::bigint FROM commerce.metaobject_definitions d;

-- name: AdminMetaobjectDefinition :one
SELECT id,type,name,storefront_access,revision,created_at,updated_at FROM commerce.metaobject_definitions WHERE id=$1;

-- name: AdminMetaobjectFields :many
SELECT f.id,f.key,f.name,f.created_at,f.value_type,f.is_list,f.public,f.required,f.filterable,
 ARRAY(SELECT t.target_definition_id FROM commerce.custom_reference_targets t WHERE t.field_id=f.id ORDER BY t.target_definition_id)::bigint[] AS targets
FROM commerce.custom_field_definitions f WHERE f.definition_id=$1 ORDER BY f.id;

-- name: AdminMetaobjectEntry :one
SELECT id,definition_id,revision,handle,status,values_json,created_at,updated_at FROM commerce.metaobject_entries WHERE id=$1 AND deleted_at IS NULL;

-- name: UpdateHTTPMetaobjectDefinition :one
UPDATE commerce.metaobject_definitions SET revision=revision+1,updated_at=now(), name=coalesce(sqlc.narg(name),name),storefront_access=coalesce(sqlc.narg(access)::text,storefront_access)
WHERE id = @id AND revision = @revision RETURNING id,revision;

-- name: EntryDefinitionID :one
SELECT definition_id FROM commerce.metaobject_entries WHERE id=$1 AND deleted_at IS NULL;

-- name: ValidCustomCommandJSON :one
WITH doc AS (SELECT @body::text AS body) SELECT (body IS JSON OBJECT WITH UNIQUE KEYS)::boolean FROM doc;

-- name: AdminCustomDefinitionPage :many
SELECT id,type,name,storefront_access,revision,created_at,updated_at FROM commerce.metaobject_definitions
WHERE id>$1 ORDER BY id LIMIT $2;

-- name: AdminCustomEntryPage :many
SELECT id,definition_id,handle,status,revision,created_at,updated_at,
 coalesce((SELECT values_json->>'label' FROM commerce.metaobject_definitions d WHERE d.id=e.definition_id AND d.type='merqa_color'),'')::text AS color_label,
 coalesce((SELECT values_json->>'hex' FROM commerce.metaobject_definitions d WHERE d.id=e.definition_id AND d.type='merqa_color'),'')::text AS swatch_hex,
 coalesce((SELECT m.url FROM commerce.metaobject_definitions d JOIN commerce.media_files m ON m.id::text=e.values_json->>'image_id' AND m.mime_type LIKE 'image/%' WHERE d.id=e.definition_id AND d.type='merqa_color'),'')::text AS swatch_image
 FROM commerce.metaobject_entries e
WHERE definition_id = @definition_id AND id > @after_id::bigint AND deleted_at IS NULL
 AND (@state::text='' OR status = @state) AND starts_with(handle,@prefix::text) ORDER BY id LIMIT @page_size::int;

-- name: AdminCustomReferencePage :many
SELECT e.entry_id,e.field_id,e.position,e.target_id
FROM commerce.custom_reference_edges e
JOIN commerce.metaobject_entries src ON src.id = e.entry_id AND src.deleted_at IS NULL
WHERE e.target_id = @target_id
 AND (e.entry_id,e.field_id,e.position) > (@after_entry_id::bigint,@after_field_id::bigint,@after_position::int)
ORDER BY e.entry_id,e.field_id,e.position LIMIT @page_size::int;

-- name: AdminOptionReferencePage :many
-- One reference per product option, even when several values link to the same entry.
SELECT o.product_id,o.id AS option_id
FROM commerce.product_options o
WHERE (o.product_id,o.id) > (@after_product::bigint,@after_option::bigint)
  AND EXISTS (SELECT FROM commerce.product_option_values v WHERE v.option_id=o.id AND v.metaobject_id = @target_id::bigint)
ORDER BY o.product_id,o.id LIMIT @page_size::int;

-- name: AdminCustomFieldPage :many
-- The two families use the same allocator. Querying by ID still binds the store.
SELECT field.* FROM (
 SELECT n.id,0::bigint AS definition_id,n.owner_type,n.namespace,n.key,n.name,n.value_type,n.is_list,n.public_read AS public,false AS required,n.filterable,n.created_at,n.revision,n.updated_at,n.position,n.copy_to_order,n.targets,n.choices,coalesce(a.name,'')::text AS app_name,coalesce(a.client_id,'')::text AS app_client_id,coalesce(to_char(a.purge_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),'')::text AS app_purge_at,(n.merchant_editable AND a.state='installed')::boolean AS merchant_editable
 FROM commerce.native_field_definitions n LEFT JOIN external_apps a ON a.id=n.external_app_id WHERE (a.purge_at IS NULL OR a.purge_at>now()) AND n.id > @after_id::bigint
 AND ((@field_id::bigint>0 AND n.id = @field_id) OR (@field_id=0 AND n.owner_type = @owner_type))
 UNION ALL
 SELECT f.id,f.definition_id,'metaobject'::text AS owner_type,''::text AS namespace,f.key,f.name,f.value_type,f.is_list,f.public,f.required,f.filterable,f.created_at,1::bigint AS revision,f.created_at AS updated_at,
  (SELECT count(*) FROM commerce.custom_field_definitions s WHERE s.definition_id=f.definition_id AND s.id<f.id)::int AS position,
  false AS copy_to_order,ARRAY(SELECT t.target_definition_id FROM commerce.custom_reference_targets t WHERE t.field_id=f.id ORDER BY t.target_definition_id)::bigint[] AS targets,ARRAY[]::text[] AS choices,''::text,''::text,''::text,false
 FROM commerce.custom_field_definitions f WHERE f.id > @after_id::bigint
 AND ((@field_id::bigint>0 AND f.id = @field_id) OR (@field_id=0 AND @owner_type::text='metaobject' AND f.definition_id = @definition_id::bigint))
) field ORDER BY id LIMIT @page_size::int;
