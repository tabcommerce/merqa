-- name: EnsureMediaUsage :exec
INSERT INTO merchant_media_usage (singleton) VALUES (true)
ON CONFLICT (singleton) DO NOTHING;

-- name: LockMediaUsage :one
SELECT allocated_bytes FROM merchant_media_usage  FOR UPDATE;

-- name: MerchantMediaAllowsWrites :one
SELECT NOT EXISTS(SELECT 1 FROM merchant_media_retention WHERE state<>'active') AS allowed;

-- name: AdjustMediaUsage :exec
UPDATE merchant_media_usage
SET allocated_bytes = allocated_bytes + sqlc.arg(delta)::bigint;

-- name: ExpireMediaReservations :one
WITH expired AS (
    UPDATE merchant_media_uploads
    SET state = 'expired'
    WHERE state = 'reserved'
      AND expires_at <= sqlc.arg(expired_on)::timestamptz
    RETURNING body_bytes
)
SELECT COALESCE(SUM(body_bytes), 0)::bigint FROM expired;

-- name: FindMediaReservation :one
SELECT id, (SELECT store_id FROM public.store_identity) AS store_id, request_id, content_type, body_bytes, source_sha256, state, expires_at
FROM merchant_media_uploads WHERE request_id = $1;

-- name: CreateMediaReservation :exec
INSERT INTO merchant_media_uploads (
    id, request_id, content_type, body_bytes, source_sha256, reserved_at, expires_at
) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: GetMediaUpload :one
SELECT id, state, expires_at, public_key FROM merchant_media_uploads
WHERE id = $1;

-- name: QueueMediaUpload :execrows
UPDATE merchant_media_uploads AS u
SET state = 'queued', validation_due_at = sqlc.arg(now_at)::timestamptz,
    validation_deadline = sqlc.arg(now_at)::timestamptz + interval '20 minutes'
WHERE u.id = sqlc.arg(id)
  AND u.state = 'reserved' AND u.expires_at > sqlc.arg(now_at)::timestamptz
  AND NOT EXISTS (SELECT 1 FROM merchant_media_retention r WHERE r.state<>'active');

-- name: CancelMediaUpload :one
UPDATE merchant_media_uploads
SET state='canceled', validation_lease=NULL, staging_cleaned=false
WHERE request_id=sqlc.arg(request_id)
  AND state IN ('reserved','queued','publishing','ready')
RETURNING body_bytes;

-- name: MerchantMediaUsageBytes :one
SELECT COALESCE((SELECT allocated_bytes FROM merchant_media_usage), 0)::bigint;
