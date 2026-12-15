-- name: PublicMetaobjectByHandle :one
SELECT id, fields::jsonb AS fields FROM commerce.public_metaobjects WHERE type=$1 AND handle=$2;

-- name: PublicMetaobjectHop :many
SELECT entry_id,targets::bigint[] AS targets FROM commerce.public_metaobject_edges
WHERE type = @type AND key = @key AND entry_id=ANY(@entries::bigint[]);

-- name: PublicMetaobjectSingleReferences :many
SELECT r.entry_id::bigint AS entry_id, r.key::text AS key, r.value_type::text AS value_type,
    r.target_id::bigint AS target_id, r.target_type::text AS target_type,
    r.target_handle::text AS target_handle, r.target_fields::jsonb AS target_fields
FROM commerce.public_metaobject_single_references(@type::text, @entries::bigint[], @keys::text[]) r;

-- name: PublicMetaobjectReferenceStamps :one
SELECT r.stamp::text AS stamp, r.mixed_keys::text[] AS mixed_keys
FROM commerce.public_metaobject_reference_stamps(@type::text, @keys::text[]) r;

-- The public projection stamp changes only when public schema or content changes.
-- name: PublicMetaobjectType :one
SELECT cursor_revision FROM commerce.public_metaobject_types WHERE type=$1;

-- name: PublicMetaobjectWindow :many
SELECT page.id, page.handle, page.fields
FROM (
    SELECT p.id::bigint AS id, p.handle::text AS handle, p.fields::jsonb AS fields, p.ordinal::bigint AS ordinal
    FROM commerce.public_metaobject_page(
        @type::text, @prefix::text, @after_id::bigint,
        @by_handle::boolean, @reverse::boolean, @after_handle::text, @window_size::int
    ) AS p
) AS page
ORDER BY page.ordinal;

-- name: CountPublicMetaobjects :one
SELECT commerce.public_metaobject_count(@type::text, @prefix::text)::bigint AS count;

-- Public entries by id for a page's Custom Data graph: public text values, and each public
-- reference field's visible targets in stored order.
-- name: PublicMetaobjectNodes :many
SELECT m.id::bigint AS id, m.type::text AS type, m.handle::text AS handle, m.fields::jsonb AS fields,
       COALESCE((SELECT jsonb_object_agg(e.key, to_jsonb(e.targets)) FROM commerce.public_metaobject_edges e
                 WHERE e.type = m.type AND e.entry_id = m.id), '{}'::jsonb)::jsonb AS edges
FROM commerce.public_metaobjects m
WHERE m.id = ANY(@ids::bigint[])
ORDER BY m.id;

-- name: PublicMetaobjectFieldTypes :many
SELECT type::text AS type, key::text AS key, value_type::text AS value_type, is_list::boolean AS is_list
FROM commerce.public_metaobject_fields
WHERE type = ANY(@types::text[]);
