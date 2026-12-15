-- name: GetFeedStore :one
-- storefront_public: shoppers and feed readers can reach the storefront. serving: the store is not leaving.
SELECT (NOT s.edge_paused AND NOT s.billing_paused AND s.suspended_at IS NULL AND NOT s.password_enabled)::boolean AS storefront_public,
  (NOT EXISTS (SELECT FROM store_exit e WHERE e.phase<>'connected'))::boolean AS serving,
  coalesce((SELECT d.host FROM domains d WHERE d.is_primary),'')::text AS host,
  coalesce(r.directory,'{"markets":[]}'::jsonb)::jsonb AS directory
FROM stores s LEFT JOIN store_runtime r ON true WHERE s.singleton;

-- name: ListFeedLinks :many
SELECT * FROM product_feed_links  ORDER BY destination,market_id,language;

-- name: CreateFeedLink :one
INSERT INTO product_feed_links(destination,market_id,language,token_hash,sealed_token)
VALUES (@destination,@market_id,@language,@token_hash,@sealed_token)
ON CONFLICT (destination,market_id,language) DO NOTHING RETURNING *;

-- name: GetFeedLink :one
SELECT * FROM product_feed_links WHERE destination = @destination AND market_id = @market_id AND language = @language;

-- name: ResetFeedLink :one
UPDATE product_feed_links SET token_hash = @token_hash,sealed_token = @sealed_token,last_fetched_at=NULL,fetched_by=NULL
WHERE destination = @destination AND market_id = @market_id AND language = @language RETURNING *;

-- name: DeleteFeedLink :one
DELETE FROM product_feed_links f WHERE f.destination = @destination AND f.market_id = @market_id AND f.language = @language
RETURNING id;

-- name: ResolveFeedToken :one
-- The bearer token digest identifies one store through a unique index. Only its store and directory are consulted.
-- A file is served only when it was published from the store's own source: published_source_id is the store's id,
-- which is what nativesource.ID answers and what the feed generator records.
-- With an opened hash, recheck admission and record a fetch only for the exact object already opened.
WITH resolved AS MATERIALIZED (
SELECT (SELECT store_id FROM public.store_identity) AS store_id,f.id,coalesce(f.object_id,f.id)::uuid AS object_id,f.destination,f.market_id,f.language,f.file_hash,f.file_size,f.generated_at,f.validated_at,
 f.source_site,f.published_source_id,
 (NOT s.edge_paused AND NOT s.billing_paused AND s.suspended_at IS NULL AND NOT s.password_enabled AND
    f.published_source_id IS NOT DISTINCT FROM (SELECT store_id FROM public.store_identity)
    AND NOT EXISTS (SELECT FROM store_exit e WHERE e.phase<>'connected')
  AND
  f.error_code <> 'bridge_update_required' AND EXISTS (
    SELECT 1 FROM jsonb_array_elements(r.directory->'markets') m WHERE m->>'id'=f.market_id AND EXISTS (SELECT 1 FROM jsonb_array_elements(m->'paths') p
      WHERE p->>'locale'=f.language AND (@multi_market::boolean OR (m->>'primary'='true' AND p->>'prefix'='')))
))::boolean AS available
FROM product_feed_links f JOIN stores s ON s.singleton
LEFT JOIN store_runtime r ON true
WHERE f.token_hash = @token_hash
), recorded AS (
  UPDATE product_feed_links f SET last_fetched_at=now(),fetched_by = @fetcher::text
  FROM resolved r
  WHERE @opened_hash::text <> '' AND r.available AND r.generated_at IS NOT NULL
    AND r.validated_at BETWEEN statement_timestamp()-interval '72 hours' AND statement_timestamp()
    AND r.object_id = @opened_object::uuid AND r.file_hash = @opened_hash::text AND r.file_size = @opened_size::bigint
    AND f.id=r.id AND f.token_hash = @token_hash
    AND coalesce(f.object_id,f.id)=r.object_id AND f.file_hash=r.file_hash AND f.file_size=r.file_size
    -- Recheck link-side admission on the live target if UPDATE waited on a writer.
    AND f.generated_at=r.generated_at AND f.validated_at=r.validated_at
    AND f.error_code <> 'bridge_update_required'
    AND f.source_site=r.source_site AND f.published_source_id IS NOT DISTINCT FROM r.published_source_id
  RETURNING f.id
)
SELECT store_id,id,object_id,destination,market_id,language,file_hash,file_size,generated_at,validated_at,available
FROM resolved WHERE @opened_hash::text = '' OR EXISTS (SELECT FROM recorded);
