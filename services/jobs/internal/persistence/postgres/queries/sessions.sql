-- First-party session counts on their way to Woo or PG (packages/contracts/analytics.md).

-- name: ExpireSessionBuffer :exec
-- Counts still undelivered after the retention window are dropped and
-- recorded per store and UTC day, so reports can disclose the gap.
WITH expired_visits AS (
 DELETE FROM commerce.analytics_pending_sessions WHERE started_at < now()-interval '31 days'
), expired_markers AS (
 DELETE FROM commerce.analytics_conversions WHERE started_at < now()-interval '31 days'
), gone AS (
 DELETE FROM session_buffer WHERE bucket_start < sqlc.arg(cutoff)::timestamptz RETURNING bucket_start,sessions
)
INSERT INTO session_drops(day,sessions)
SELECT (bucket_start AT TIME ZONE 'UTC')::date,sum(sessions)::bigint FROM gone GROUP BY 1
ON CONFLICT(day) DO UPDATE SET sessions=session_drops.sessions+EXCLUDED.sessions;

-- name: ClaimedSessionBatch :one
-- The oldest frozen batch keeps its original destination on every retry.
SELECT batch_id::uuid AS batch_id,deliver_to_pg
FROM session_buffer WHERE batch_id IS NOT NULL ORDER BY claimed_at,batch_id LIMIT 1;

-- name: ClaimSessionBatch :execrows
-- Freezes closed open rows into one new batch. Later counts for the same key
-- start a new open row, so a claimed batch never changes.
UPDATE session_buffer b SET batch_id=sqlc.arg(batch_id)::uuid,claimed_at=sqlc.arg(claimed_at)::timestamptz,
 deliver_to_pg=sqlc.arg(deliver_to_pg)::boolean
FROM (
 SELECT o.bucket_start,o.channel,o.source,o.landing,o.device,o.country FROM session_buffer o
 WHERE o.batch_id IS NULL AND o.bucket_start < sqlc.arg(closed_before)::timestamptz
 ORDER BY o.bucket_start,o.channel,o.source,o.landing,o.device,o.country LIMIT sqlc.arg(max_rows)::int FOR UPDATE SKIP LOCKED
) picked
WHERE b.batch_id IS NULL AND b.bucket_start=picked.bucket_start AND b.channel=picked.channel
 AND b.source=picked.source AND b.landing=picked.landing AND b.device=picked.device AND b.country=picked.country;

-- name: SessionBatchRows :many
SELECT bucket_start,channel,source,landing,device,country,sessions,cart_sessions,checkout_sessions
FROM session_buffer WHERE batch_id=$1 AND NOT deliver_to_pg
ORDER BY bucket_start,channel,source,landing,device,country;

-- name: DeleteSessionBatch :exec
WITH acknowledged AS (
    DELETE FROM session_buffer b WHERE b.batch_id = sqlc.arg('batch_id') AND NOT b.deliver_to_pg
    RETURNING b.bucket_start
)
INSERT INTO store_job_status AS s(job,last_run_at,activity_at)
SELECT 'session_delivery',now(),max(a.bucket_start)+interval '15 minutes'
FROM acknowledged a HAVING count(*)>0
ON CONFLICT(job) DO UPDATE SET activity_at=greatest(s.activity_at,EXCLUDED.activity_at);
