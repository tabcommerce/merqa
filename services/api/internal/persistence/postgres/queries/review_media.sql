-- name: LockReviewMediaAuthority :one
SELECT r.id FROM commerce.review_records r
JOIN stores s ON s.singleton
WHERE r.source_id=sqlc.arg(source_id) AND r.id=sqlc.arg(review_id)
  AND r.parent_id IS NULL AND r.status IN ('approved','unapproved')
  AND ((r.draft_expires_at IS NULL AND sqlc.arg(draft_binding)::text='') OR
       (r.draft_expires_at>clock_timestamp() AND r.purchase_binding=sqlc.arg(draft_binding)::text AND r.product_id=sqlc.arg(draft_product)::bigint))
  AND NOT s.edge_paused AND NOT s.billing_paused AND s.suspended_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM store_exit e)
FOR SHARE OF r,s;

-- name: EnsureReviewMediaUsage :exec
INSERT INTO merchant_media_usage (singleton) VALUES (true) ON CONFLICT (singleton) DO NOTHING;

-- name: LockReviewMediaUsage :one
SELECT allocated_bytes FROM merchant_media_usage  FOR UPDATE;

-- name: ReviewMediaRetentionActive :one
SELECT NOT EXISTS (SELECT 1 FROM merchant_media_retention WHERE state<>'active') AS active;

-- name: AdjustReviewMediaUsage :exec
UPDATE merchant_media_usage SET allocated_bytes=allocated_bytes+sqlc.arg(delta)::bigint;

-- name: CountReviewMediaSlots :one
SELECT count(*) FILTER (WHERE content_type LIKE 'image/%') AS photos,
       count(*) FILTER (WHERE content_type LIKE 'video/%') AS videos
FROM commerce.review_media_uploads WHERE source_id=$1 AND review_id=$2
  AND state IN ('reserved','queued','validating','ready');

-- name: CreateReviewMediaUpload :exec
INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,
    content_type,body_bytes,source_sha256,reserved_at,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9);

-- name: FindReviewMediaRequest :one
SELECT source_id,review_id,id,content_type,body_bytes,source_sha256,expires_at,state
FROM commerce.review_media_uploads WHERE request_id=$1;

-- name: QueueReviewMediaUpload :one
UPDATE commerce.review_media_uploads SET state=CASE WHEN state='reserved' THEN 'queued' ELSE state END
WHERE source_id=$1 AND review_id=$2 AND id=$3
  AND ((state='reserved' AND expires_at>sqlc.arg(now_at)::timestamptz) OR state IN ('queued','validating','ready'))
RETURNING state;

-- name: ReleaseStaleReviewMediaUploads :one
WITH batch AS (
    SELECT u.id FROM commerce.review_media_uploads u WHERE u.state='reserved'
      AND (u.expires_at<=sqlc.arg(now_at)::timestamptz OR sqlc.arg(revoke_all)::boolean)
    ORDER BY u.expires_at,u.id LIMIT 100
), released AS (
    UPDATE commerce.review_media_uploads u SET state=CASE WHEN u.expires_at<=sqlc.arg(now_at)::timestamptz THEN 'expired' ELSE 'canceled' END
    WHERE u.id IN (SELECT id FROM batch) AND u.state='reserved'
    RETURNING body_bytes
)
SELECT coalesce(sum(body_bytes),0)::bigint AS released FROM released;

-- name: PendingReviewStageCleanup :many
SELECT (SELECT store_id FROM public.store_identity) AS store_id,source_id,review_id,id,content_type,body_bytes,source_sha256
FROM commerce.review_media_uploads WHERE NOT staging_cleaned AND state IN ('expired','canceled','rejected','ready')
  AND expires_at+interval '60 seconds'<=sqlc.arg(now_at)::timestamptz
ORDER BY expires_at,id LIMIT 100;

-- name: AckReviewStageCleanup :execrows
UPDATE commerce.review_media_uploads SET staging_cleaned=true
WHERE source_id=$1 AND review_id=$2 AND id=$3 AND state IN ('expired','canceled','rejected','ready')
  AND expires_at+interval '60 seconds'<=sqlc.arg(now_at)::timestamptz;
