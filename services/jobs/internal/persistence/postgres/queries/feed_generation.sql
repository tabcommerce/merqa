-- name: FeedGenerationScope :one
SELECT ss.version AS generation,(SELECT store_id FROM public.store_identity) AS source_id,r.revision,d.host,r.directory
FROM commerce.store_settings ss CROSS JOIN stores s
JOIN store_runtime r ON true JOIN domains d ON d.is_primary
WHERE ss.id=1 AND NOT s.password_enabled AND s.suspended_at IS NULL
 AND NOT EXISTS(SELECT FROM store_exit e WHERE e.phase<>'connected');

-- name: ListFeedGenerationLinks :many
SELECT id,destination,market_id,language,coalesce(object_id,id)::uuid AS object_id,
       coalesce(published_key,id)::uuid AS published_key,file_hash,file_size,generated_at
FROM product_feed_links ORDER BY id;

-- name: ReserveFeedGeneration :one
-- Until the deadline this unique upload belongs to its writer. After it, only GC can claim it.
INSERT INTO product_feed_reclaims(object_id,file_hash,attempted_at)
VALUES(sqlc.arg(object_id), sqlc.arg(file_hash), clock_timestamp()+interval '12 minutes')
RETURNING ticket;

-- name: ConsumeFeedReservations :execrows
-- Only random v4 upload tickets can publish. GC rotates them to v7.
-- GC uses the same advisory namespace. A publication started before its lease
-- expires can still be uncommitted when GC begins reading the old ticket.
WITH reserved AS MATERIALIZED (
 SELECT ticket,object_id FROM product_feed_reclaims WHERE uuid_extract_version(ticket)=4 AND ticket=ANY(sqlc.arg(tickets)::uuid[]) AND attempted_at>clock_timestamp()
)
DELETE FROM product_feed_reclaims r USING reserved v
WHERE r.ticket=v.ticket AND r.attempted_at>clock_timestamp()
 AND pg_try_advisory_xact_lock(704131994,hashtext(v.object_id::text));

-- name: PublishFeedGeneration :execrows
UPDATE product_feed_links AS f SET file_hash=p.file_hash,object_id=p.object_id,published_key=p.published_key,
 file_size=p.file_size,items=p.items,published_source_id=sqlc.arg(source_id)::uuid,source_site='',error_code='',
 generated_at=clock_timestamp(),validated_at=clock_timestamp()
FROM jsonb_to_recordset(sqlc.arg(copies)::jsonb) AS p(link_id uuid,object_id uuid,published_key uuid,file_hash text,file_size bigint,items integer)
WHERE f.id=p.link_id;
