-- name: ListDueFeedConnections :many
-- Least-recently-visited first (store_job_status of this sweep), so a sweep cut by its deadline
-- starts the next one with the stores it did not finish.
SELECT c.store_id AS store_id FROM public.store_identity c
LEFT JOIN store_job_status s ON s.job=sqlc.arg(job)
WHERE EXISTS(SELECT FROM product_feed_links f)
AND (coalesce(s.consecutive_failures,0)=0 OR s.last_run_at <= sqlc.arg('as_of')::timestamptz -
    (least(15, power(2, least(s.consecutive_failures,4))) * interval '1 minute'))
ORDER BY s.last_run_at ASC NULLS FIRST, c.store_id;

-- name: ListFeedCopies :many
SELECT id,destination,market_id,language,coalesce(object_id,id)::uuid AS object_id,file_hash,file_size
FROM product_feed_links;

-- name: SetFeedCopyErrors :exec
UPDATE product_feed_links AS f SET error_code=e.value
FROM jsonb_each_text(@errors::jsonb) AS e WHERE f.id=e.key::uuid;

-- name: ListFeedIDRules :many
SELECT destination,base,prefix,suffix,meta_key,inherit,fallback_prefix FROM feed_id_rules WHERE choice <> 'inherit';

-- name: TryLockFeedSlot :one
-- Only a download and its PUT occupy a copy slot.
SELECT CASE WHEN pg_try_advisory_lock(704131993, 0) THEN 0
            WHEN pg_try_advisory_lock(704131993, 1) THEN 1 ELSE -1 END::int AS slot;

-- name: UnlockFeedSlot :exec
SELECT pg_advisory_unlock(704131993, @slot::int);

-- name: ClaimFeedReclaims :many
-- An uncommitted publication either holds the version lock or has
-- consumed the ticket. Rotate due tickets before releasing the connection.
WITH due AS MATERIALIZED (
 SELECT ticket,attempted_at FROM product_feed_reclaims
 WHERE get_byte(uuid_send(object_id),0) % 2 = @slot::int
 AND attempted_at<=clock_timestamp()
 ORDER BY attempted_at,ticket LIMIT 64 FOR UPDATE SKIP LOCKED
), claimed AS (
 UPDATE product_feed_reclaims AS r
 SET ticket=uuidv7(), attempted_at=clock_timestamp()+interval '30 seconds'
 FROM due WHERE r.ticket=due.ticket
 AND pg_try_advisory_xact_lock(704131994,hashtext(r.object_id::text))
 RETURNING r.object_id,r.file_hash,r.ticket,due.attempted_at AS prior
)
SELECT object_id,file_hash,ticket FROM claimed ORDER BY prior,ticket;

-- name: ListFeedReclaims :many
SELECT r.object_id,r.file_hash,r.ticket
FROM product_feed_reclaims r WHERE get_byte(uuid_send(r.object_id),0) % 2 = @slot::int
AND r.attempted_at <= clock_timestamp()
ORDER BY r.attempted_at,r.ticket LIMIT 64;

-- name: FinishFeedReclaims :exec
WITH retried AS (
 UPDATE product_feed_reclaims SET attempted_at=clock_timestamp() WHERE ticket=ANY(@failed::uuid[])
)
DELETE FROM product_feed_reclaims WHERE ticket=ANY(@finished::uuid[]);

-- name: LockAvailableFeedObjects :many
-- Even when different stores share a legacy object, both paths use the physical key.
SELECT object_id::uuid FROM unnest(@object_ids::uuid[]) AS v(object_id)
WHERE pg_try_advisory_lock(704131994, hashtext(v.object_id::text));

-- name: FeedReclaimReferenced :one
-- The same physical key may be inventoried without an owning store. Missing/stale tickets yield no row.
SELECT EXISTS (SELECT 1 FROM product_feed_links f WHERE coalesce(f.object_id,f.id)=r.object_id AND f.file_hash=r.file_hash)::boolean
FROM product_feed_reclaims r WHERE r.ticket = @ticket AND r.object_id = @object_id;

-- name: EnqueueInventoriedFeeds :execrows
INSERT INTO product_feed_reclaims(object_id,file_hash)
SELECT p.object_id, p.file_hash
FROM jsonb_to_recordset(@versions::jsonb) AS p(object_id uuid,file_hash text)
WHERE NOT EXISTS (SELECT 1 FROM product_feed_links f WHERE coalesce(f.object_id,f.id)=p.object_id AND f.file_hash=p.file_hash)
AND NOT EXISTS (SELECT 1 FROM product_feed_reclaims r WHERE r.object_id=p.object_id AND r.file_hash=p.file_hash AND r.attempted_at>clock_timestamp())
ON CONFLICT DO NOTHING;

-- name: ClearFeedSessionLocks :exec
SELECT pg_advisory_unlock_all();
