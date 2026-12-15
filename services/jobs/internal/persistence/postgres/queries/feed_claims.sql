-- name: CaptureFeedClaimSource :one
SELECT (SELECT store_id FROM public.store_identity) AS source_id FROM commerce.store_settings s WHERE s.id=1 AND s.version = @generation::bigint
 AND NOT EXISTS (SELECT FROM store_exit e WHERE e.phase<>'connected');

-- name: FenceFeedClaims :one
SELECT (SELECT store_id FROM public.store_identity) AS source_id FROM commerce.store_settings s WHERE s.id=1 AND s.version = @generation::bigint
 AND NOT EXISTS (SELECT FROM store_exit e WHERE e.phase<>'connected') AND (SELECT store_id FROM public.store_identity) = @expected_source_id::uuid FOR UPDATE OF s;

-- name: ReadFeedClaimFacts :many
SELECT i.id::bigint AS owner_id,CASE WHEN p.id IS NOT NULL THEN 'product' WHEN v.id IS NOT NULL THEN 'variation' ELSE '' END::text AS kind,
 coalesce(v.product_id,0)::bigint AS parent_id,coalesce(v.sku,p.sku,'')::text AS sku,coalesce(parent.sku,'')::text AS parent_sku,
 coalesce(v.metadata->>sqlc.arg(meta_field)::text,p.metadata->>sqlc.arg(meta_field)::text,'')::text AS meta,coalesce(parent.metadata->>sqlc.arg(meta_field)::text,'')::text AS parent_meta,
 (v.id IS NOT NULL AND parent.id IS NULL OR v.id IS NOT NULL AND p.id IS NOT NULL)::boolean AS uncertain
FROM unnest(@owners::bigint[]) AS i(id)
LEFT JOIN commerce.products p ON p.id=i.id
LEFT JOIN commerce.product_variants v ON v.id=i.id
LEFT JOIN commerce.products parent ON parent.id=v.product_id;

-- name: ReadFeedClaims :many
SELECT owner_id,preferred,offer_id FROM commerce.product_feed_id_claims
WHERE source_id = @source_id AND rule_key = @rule_key AND claim_kind = @claim_kind
  AND (owner_id=ANY(@owners::bigint[]) OR offer_id=ANY(@offers::text[]));

-- name: ReleaseFeedClaims :execrows
DELETE FROM commerce.product_feed_id_claims c USING jsonb_to_recordset(@claims::jsonb) AS v(owner_id bigint,preferred text,offer_id text)
WHERE c.source_id = @source_id AND c.rule_key = @rule_key AND c.claim_kind = @claim_kind
  AND c.owner_id=v.owner_id AND c.offer_id=v.offer_id AND c.preferred=v.preferred;

-- name: InsertFeedClaims :exec
-- Conflicts abort; never overwrite a different owner, never ignore a loser.
INSERT INTO commerce.product_feed_id_claims(source_id,rule_key,claim_kind,owner_id,preferred,offer_id)
SELECT @source_id,@rule_key,@claim_kind,v.owner_id,v.preferred,v.offer_id
FROM jsonb_to_recordset(@claims::jsonb) AS v(owner_id bigint,preferred text,offer_id text);

-- name: SnapshotFeedClaims :many
-- One row per owner only while this snapshot is the specified verified source.
-- The ID-based rules deliberately do not have a persisted claim.
SELECT i.id::bigint AS owner_id,coalesce(cl.preferred,'')::text AS preferred,coalesce(cl.offer_id,'')::text AS offer_id
FROM commerce.store_settings s CROSS JOIN unnest(@owners::bigint[]) AS i(id)
LEFT JOIN commerce.product_feed_id_claims cl ON cl.source_id = @expected_source_id::uuid
 AND cl.rule_key = @rule_key AND cl.claim_kind = @claim_kind AND cl.owner_id=i.id
WHERE (SELECT store_id FROM public.store_identity) = @expected_source_id::uuid AND s.id=1 AND s.version = @generation::bigint
 AND NOT EXISTS (SELECT FROM store_exit e WHERE e.phase<>'connected');
