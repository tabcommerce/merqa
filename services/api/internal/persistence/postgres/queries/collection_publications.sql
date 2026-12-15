-- name: RecomputeCollectionMembers :many
SELECT collection_id::bigint,product_id::bigint FROM commerce.recompute_collection_members(@collections::bigint[],@products::bigint[],@native_source::uuid);

-- name: CollectionsReferencingMetafields :many
SELECT c.id,c.rules,c.sources FROM commerce.collections c
WHERE EXISTS (SELECT FROM jsonb_array_elements(CASE WHEN jsonb_array_length(c.sources)>0 THEN c.sources
 ELSE jsonb_build_array(jsonb_build_object('rules',c.rules)) END) s,
 jsonb_array_elements(nullif(s#>'{rules,conditions}','null'::jsonb)) condition
 WHERE condition->>'field'='metafield' AND condition->>'metafield_key'=ANY(@keys::text[])
 AND NOT coalesce((condition->>'disabled')::bool,false)) ORDER BY c.id;

-- name: DisableDeletedMetafieldRules :exec
UPDATE commerce.collections c SET sources=u.sources,rules=u.rules,version=c.version+1,updated_at=now()
FROM jsonb_to_recordset(@updates::jsonb) AS u(id bigint,sources jsonb,rules jsonb) WHERE c.id=u.id;

-- name: ClearProductFieldPage :many
WITH selected AS MATERIALIZED (
 SELECT d.id,d.values_json FROM commerce.native_metafield_documents d
 WHERE d.owner_type='product' AND d.source_id = @source_id AND d.id > @after_id::bigint
 AND d.values_json #> ARRAY[@namespace::text,@key::text] IS NOT NULL ORDER BY d.id LIMIT 32
), updated AS (
 UPDATE commerce.native_metafield_documents d SET values_json=CASE WHEN
 ((s.values_json -> @namespace::text) - @key::text)='{}'::jsonb THEN s.values_json - @namespace::text
 ELSE s.values_json #- ARRAY[@namespace::text,@key::text] END,revision=d.revision+1,updated_at=now()
 FROM selected s WHERE d.id=s.id RETURNING d.id,s.values_json AS old_values,d.values_json
) SELECT id,old_values::jsonb,values_json::jsonb FROM updated ORDER BY id;

-- name: DeleteProductField :one
DELETE FROM commerce.native_field_definitions WHERE external_app_id IS NULL AND id = @id AND revision = @revision AND owner_type='product' RETURNING namespace,key;

-- name: TermRuleScope :one
-- What renaming or deleting a tag or brand can move: the collections with a
-- rule on one of its names, and the products that carry it.
SELECT coalesce((SELECT array_agg(c.id) FROM commerce.collections c
    WHERE EXISTS (SELECT FROM jsonb_array_elements(CASE WHEN jsonb_typeof(c.sources)='array' AND jsonb_array_length(c.sources)>0 THEN c.sources
        ELSE jsonb_build_array(jsonb_build_object('rules',c.rules)) END) s,
      jsonb_array_elements(nullif(s#>'{rules,conditions}','null'::jsonb)) condition
      WHERE condition->>'field' = @field::text AND lower(trim(condition->>'value')) = ANY(@names::text[]))), '{}')::bigint[] AS collections,
  coalesce(CASE @field::text
    WHEN 'tag' THEN (SELECT array_agg(l.product_id) FROM commerce.product_tag_links l WHERE l.tag_id = @term_id::bigint)
    WHEN 'brand' THEN (SELECT array_agg(l.product_id) FROM commerce.product_brand_links l WHERE l.brand_id = @term_id::bigint) END, '{}')::bigint[] AS products;
