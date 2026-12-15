-- name: PurgeBacklog :one
SELECT EXISTS (
 SELECT FROM commerce.cdn_purge_outbox WHERE status='dead' OR
 (status='pending' AND (created_at < now() - interval '30 seconds' OR last_error IS NOT NULL))
) AS degraded;
