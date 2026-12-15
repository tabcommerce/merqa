-- name: ClaimCDNPurge :one
WITH due AS (
 SELECT event_id FROM commerce.cdn_purge_outbox
 WHERE status='pending' AND next_attempt_at <= now()
 ORDER BY next_attempt_at, event_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE commerce.cdn_purge_outbox o SET attempts=attempts+1, next_attempt_at=now()+interval '1 minute'
FROM due WHERE o.event_id=due.event_id
RETURNING o.event_id,o.revision,o.attempts;

-- name: FinishCDNPurge :execrows
UPDATE commerce.cdn_purge_outbox SET status=sqlc.arg(outcome), last_error=nullif(sqlc.arg(reason)::text,''),
 next_attempt_at=now()+make_interval(secs=>sqlc.arg(delay_seconds)::integer)
WHERE event_id=sqlc.arg(event_id) AND attempts=sqlc.arg(attempts) AND status='pending';

-- name: NextCDNPurge :one
SELECT min(next_attempt_at)::timestamptz FROM commerce.cdn_purge_outbox WHERE status='pending';

-- name: CDNPurgeStoreOpen :one
SELECT public.store_is_open()::boolean;
