-- name: ReadCapacity :one
SELECT version,retention_days,daily_upload_bytes FROM commerce.support_capacity WHERE singleton;

-- name: LockCapacity :one
SELECT version,retention_days,daily_upload_bytes FROM commerce.support_capacity WHERE singleton FOR UPDATE;

-- name: CapacityImpact :one
WITH bounds AS (
 SELECT commerce.support_cutoff(now())::timestamptz AS oldest, now()-sqlc.arg(days)::integer*interval '24 hours' AS next_cutoff
)
SELECT count(*) AS expiring_messages,
 coalesce(sum(octet_length(body)),0)::bigint AS expiring_text_bytes,
 (SELECT count(*) FROM commerce.support_conversations,bounds WHERE last_at>oldest AND last_at<=next_cutoff)::bigint AS expiring_conversations
FROM commerce.support_messages,bounds WHERE created_at>oldest AND created_at<=next_cutoff;

-- name: ChangeCapacity :exec
UPDATE commerce.support_capacity SET version=version+1,
 retained_after=greatest(retained_after,clock_timestamp()-least(retention_days,sqlc.arg(days)::integer)*interval '24 hours'),
 retention_days=sqlc.arg(days)::integer,daily_upload_bytes=sqlc.arg(daily_upload_bytes)::bigint
WHERE singleton;

-- name: CapacityReceipt :one
SELECT version,retention_days,daily_upload_bytes,confirm_expiry FROM commerce.support_capacity_receipts
WHERE actor_id=$1 AND client_key=$2;

-- name: RecordCapacity :exec
INSERT INTO commerce.support_capacity_receipts (actor_id,client_key,version,retention_days,daily_upload_bytes,confirm_expiry)
VALUES ($1,$2,$3,$4,$5,$6);

-- name: UsageNow :one
SELECT
 (SELECT coalesce(sum(octet_length(body)),0) FROM commerce.support_messages
    WHERE created_at>(SELECT commerce.support_cutoff(now())::timestamptz))::bigint AS text_bytes,
 (SELECT coalesce(sum(size_bytes),0) FROM commerce.support_files WHERE expires_at>now())::bigint AS attachment_bytes,
 coalesce((SELECT uploaded_bytes FROM commerce.support_usage WHERE day=(now() AT TIME ZONE 'UTC')::date),0)::bigint AS uploaded_bytes;

-- name: UsageTrend :many
SELECT day,uploaded_bytes,text_bytes,attachment_bytes,sampled_at FROM commerce.support_usage
WHERE day>=(now() AT TIME ZONE 'UTC')::date-29 ORDER BY day;
