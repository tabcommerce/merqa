-- name: CreateMetaobjectDefinition :one
INSERT INTO commerce.metaobject_definitions (type,name,storefront_access)
VALUES ($1,$2,$3) RETURNING id, revision;

-- name: InsertMetaobjectFields :exec
INSERT INTO commerce.custom_field_definitions (definition_id,key,name,value_type,public,required,is_list,filterable)
SELECT @definition_id,x."Key",x."Name",coalesce(x."Type",'single_line_text_field'),x."Public",x."Required",coalesce(x."List",false),coalesce(x."Filterable",false)
FROM jsonb_to_recordset(@fields::jsonb) AS x("Key" text,"Name" text,"Type" text,"Public" boolean,"Required" boolean,"List" boolean,"Filterable" boolean);

-- name: InsertCustomReferenceTargets :exec
INSERT INTO commerce.custom_reference_targets (field_id,target_definition_id)
SELECT f.id,unnest(x."Targets") FROM commerce.custom_field_definitions f
JOIN jsonb_to_recordset(@fields::jsonb) AS x("Key" text,"Targets" bigint[]) ON x."Key"=f.key
WHERE f.definition_id = @definition_id;

-- name: AdvanceMetaobjectDefinition :one
UPDATE commerce.metaobject_definitions d SET revision=d.revision+1, updated_at=now()
WHERE d.id=$1 AND d.revision=$2 AND
    (SELECT count(*) FROM commerce.custom_field_definitions f WHERE f.definition_id=$1)<100
RETURNING d.id,d.revision;

-- name: LockCustomDataGraph :exec
SELECT pg_advisory_xact_lock(hashtextextended('custom-data:' || (SELECT store_id FROM public.store_identity)::uuid::text,0));

-- name: LockMetaobjectDefinition :one
SELECT revision FROM commerce.metaobject_definitions WHERE id=$1 FOR SHARE;

-- name: MetaobjectFieldRules :many
SELECT key, value_type, required, is_list FROM commerce.custom_field_definitions WHERE definition_id=$1;

-- name: CreateMetaobjectEntry :one
INSERT INTO commerce.metaobject_entries (definition_id,handle,status,values_json)
VALUES ($1,$2,$3,$4) RETURNING id, revision;

-- name: LockMetaobjectEntry :one
SELECT revision, status, handle, values_json FROM commerce.metaobject_entries
WHERE definition_id=$1 AND id=$2 AND deleted_at IS NULL FOR UPDATE;

-- name: UpdateMetaobjectEntry :one
UPDATE commerce.metaobject_entries SET revision=revision+1, status=$3, handle=$4, values_json=$5, updated_at=now()
WHERE id=$1 AND revision=$2 RETURNING id, revision;

-- name: ClearMetaobjectEdges :exec
DELETE FROM commerce.custom_reference_edges e WHERE e.entry_id=$1 AND e.field_id IN (
 SELECT f.id FROM commerce.custom_field_definitions f WHERE f.definition_id=$2 AND f.key=ANY(sqlc.arg(changed)::text[])
);

-- name: SetMetaobjectEdges :execrows
INSERT INTO commerce.custom_reference_edges (definition_id,entry_id,field_id,position,target_definition_id,target_id)
SELECT @definition_id,@entry_id,f.id,x.pos,t.definition_id,t.id
FROM jsonb_to_recordset(@edges::jsonb) AS x(key text,pos integer,id bigint)
JOIN commerce.custom_field_definitions f ON f.definition_id = @definition_id AND f.key=x.key
JOIN commerce.metaobject_entries t ON t.id=x.id AND t.deleted_at IS NULL
JOIN commerce.custom_reference_targets a ON a.field_id=f.id AND a.target_definition_id=t.definition_id;

-- name: ClearMetaobjectTextIndex :exec
DELETE FROM commerce.custom_text_index i WHERE i.entry_id=$1 AND i.field_id IN (
 SELECT f.id FROM commerce.custom_field_definitions f WHERE f.definition_id=$2 AND f.key=ANY(sqlc.arg(changed)::text[])
);

-- name: SetMetaobjectTextIndex :exec
INSERT INTO commerce.custom_text_index (definition_id,entry_id,field_id,value,unique_id)
SELECT f.definition_id,@entry_id,f.id, @values_json::jsonb ->> f.key, f.value_type='id'
FROM commerce.custom_field_definitions f
WHERE f.definition_id = @definition_id AND f.key=ANY(@changed::text[])
  AND (f.filterable OR f.value_type='id') AND jsonb_typeof(@values_json::jsonb -> f.key)='string';

-- name: IndexedMetaobjectField :one
SELECT id FROM commerce.custom_field_definitions WHERE definition_id=$1 AND key=$2 AND filterable;

-- name: FilterMetaobjectIDs :many
SELECT entry_id FROM commerce.custom_text_index
WHERE definition_id=$1 AND field_id=$2 AND value=$3 AND entry_id>$4 ORDER BY entry_id LIMIT $5;

-- name: HasIncomingMetaobjectEdges :one
SELECT EXISTS(SELECT FROM commerce.custom_reference_edges WHERE target_id=$1 AND entry_id<>$1
 UNION ALL SELECT FROM commerce.product_option_values WHERE metaobject_id=$1);

-- name: DropMetaobjectEdges :exec
DELETE FROM commerce.custom_reference_edges WHERE entry_id=$1;

-- name: DropMetaobjectTextIndex :exec
DELETE FROM commerce.custom_text_index WHERE entry_id=$1;

-- name: TombstoneMetaobjectEntry :one
UPDATE commerce.metaobject_entries SET revision=revision+1,status='draft',values_json='{}',deleted_at=now(),updated_at=now()
WHERE id=$1 AND revision=$2 AND deleted_at IS NULL RETURNING id,revision;

-- name: ClaimCustomDataCommand :execrows
INSERT INTO commerce.custom_data_commands (operation,idempotency_key,request_digest) VALUES ($1,$2,$3)
ON CONFLICT (operation,idempotency_key) DO NOTHING;

-- name: ReadCustomDataResult :one
SELECT request_digest,result_id,result_revision,result_json FROM commerce.custom_data_commands WHERE operation=$1 AND idempotency_key=$2;

-- name: FinishCustomDataCommand :exec
UPDATE commerce.custom_data_commands SET result_id=$3,result_revision=$4,result_json=$5 WHERE operation=$1 AND idempotency_key=$2;

-- name: PruneCustomDataCommands :exec
DELETE FROM commerce.custom_data_commands c WHERE (c.operation,c.idempotency_key) IN (
    SELECT expired.operation,expired.idempotency_key FROM commerce.custom_data_commands expired
    WHERE expired.expires_at <= now() ORDER BY expired.expires_at LIMIT 100 FOR UPDATE SKIP LOCKED
);
