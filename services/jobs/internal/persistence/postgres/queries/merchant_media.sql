-- name: ClaimMediaPublication :one
WITH candidate AS (
    SELECT id FROM merchant_media_uploads
    WHERE validation_deadline > sqlc.arg(now_at)::timestamptz
      AND NOT EXISTS (SELECT 1 FROM merchant_media_retention r WHERE r.state<>'active')
      AND validation_due_at <= sqlc.arg(now_at)::timestamptz AND validation_attempts < 8
      AND (state = 'queued' OR (state = 'publishing' AND validation_leased_until <= sqlc.arg(now_at)::timestamptz))
    ORDER BY validation_due_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE merchant_media_uploads AS u
SET state = 'publishing', validation_lease = sqlc.arg(lease_id),
    validation_leased_until = sqlc.arg(now_at)::timestamptz + CASE WHEN u.content_type LIKE 'video/%' THEN interval '5 minutes' ELSE interval '90 seconds' END,
    validation_attempts = u.validation_attempts + 1
FROM candidate WHERE u.id = candidate.id
RETURNING (SELECT store_id FROM public.store_identity) AS store_id, u.id, u.body_bytes, u.content_type, u.source_sha256, u.publication_id, u.validation_attempts, u.public_key;

-- name: ClaimMediaPublications :many
WITH candidate AS (
    SELECT id FROM merchant_media_uploads
    WHERE validation_deadline > sqlc.arg(now_at)::timestamptz
      AND NOT EXISTS (SELECT 1 FROM merchant_media_retention r WHERE r.state<>'active')
      AND validation_due_at <= sqlc.arg(now_at)::timestamptz AND validation_attempts < 8
      AND (state = 'queued' OR (state = 'publishing' AND validation_leased_until <= sqlc.arg(now_at)::timestamptz))
    ORDER BY validation_due_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 8
)
UPDATE merchant_media_uploads AS u
SET state = 'publishing', validation_lease = sqlc.arg(lease_id),
    validation_leased_until = sqlc.arg(now_at)::timestamptz + CASE WHEN u.content_type LIKE 'video/%' THEN interval '5 minutes' ELSE interval '90 seconds' END,
    validation_attempts = u.validation_attempts + 1
FROM candidate WHERE u.id = candidate.id
RETURNING (SELECT store_id FROM public.store_identity) AS store_id, u.id, u.body_bytes, u.content_type, u.source_sha256, u.publication_id, u.validation_attempts, u.public_key;

-- name: RecordMediaPublicationKey :execrows
UPDATE merchant_media_uploads SET public_key=sqlc.arg(public_key)
WHERE id=sqlc.arg(id) AND state='publishing'
  AND validation_lease=sqlc.arg(lease_id) AND validation_leased_until > sqlc.arg(now_at)::timestamptz
  AND validation_deadline > sqlc.arg(now_at)::timestamptz
  AND (public_key='' OR public_key=sqlc.arg(public_key));

-- name: ReadyMediaPublication :execrows
UPDATE merchant_media_uploads
SET state='ready', validation_lease=NULL,
    body_bytes=CASE WHEN sqlc.arg(published_bytes)::bigint > 0 THEN sqlc.arg(published_bytes)::bigint ELSE body_bytes END
WHERE id=sqlc.arg(id) AND state='publishing'
  AND validation_lease=sqlc.arg(lease_id) AND validation_leased_until > sqlc.arg(now_at)::timestamptz
  AND validation_deadline > sqlc.arg(now_at)::timestamptz
  AND public_key=sqlc.arg(public_key) AND public_key<>'';

-- name: RegisterPublishedMedia :exec
INSERT INTO commerce.media_files(name, filename, storage_key, url, mime_type, size_bytes, idempotency_key)
SELECT regexp_replace(u.public_key, '^.*/', ''), regexp_replace(u.public_key, '^.*/', ''),
       u.public_key, sqlc.arg(public_url)::text, u.content_type, u.body_bytes, u.id::text
FROM merchant_media_uploads u WHERE u.id=sqlc.arg(id) AND u.state='ready';

-- name: RetryMediaPublication :exec
UPDATE merchant_media_uploads SET state='queued', validation_lease=NULL, validation_due_at=sqlc.arg(retry_at)
WHERE id=sqlc.arg(id) AND state='publishing'
  AND validation_lease=sqlc.arg(lease_id);

-- name: RequeueMediaPublication :exec
-- The worker itself was stopped (shutdown or its task timeout): the claim is returned at once and
-- the attempt it took is given back, so a merchant's upload is never expired by Jobs' own interruptions.
UPDATE merchant_media_uploads SET state='queued', validation_lease=NULL, validation_due_at=sqlc.arg(retry_at),
    validation_attempts=GREATEST(validation_attempts-1, 0)
WHERE id=sqlc.arg(id) AND state='publishing'
  AND validation_lease=sqlc.arg(lease_id);

-- name: LockMediaUsage :one
SELECT allocated_bytes FROM merchant_media_usage FOR UPDATE;

-- name: ReleaseMediaBytes :exec
UPDATE merchant_media_usage SET allocated_bytes=GREATEST(0, allocated_bytes - sqlc.arg(released)::bigint)
WHERE singleton;

-- name: AdjustMediaBytes :exec
UPDATE merchant_media_usage SET allocated_bytes=GREATEST(0, allocated_bytes + sqlc.arg(delta)::bigint)
WHERE singleton;

-- name: RejectClaimedMedia :one
UPDATE merchant_media_uploads SET state='rejected', validation_lease=NULL
WHERE id=sqlc.arg(id) AND state='publishing'
  AND validation_lease=sqlc.arg(lease_id) RETURNING body_bytes;

-- name: ReclaimExpiredMediaBatch :exec
WITH candidates AS (
    SELECT 1 FROM merchant_media_uploads
    WHERE (state='reserved' AND expires_at<=sqlc.arg(now_at)::timestamptz)
       OR (state IN ('queued','publishing') AND (validation_deadline<=sqlc.arg(now_at)::timestamptz OR validation_attempts>=8)
           AND (state='queued' OR validation_leased_until<=sqlc.arg(now_at)::timestamptz))
    LIMIT 1
), locked AS (
    SELECT m.singleton FROM merchant_media_usage m JOIN candidates c ON true
    FOR UPDATE OF m SKIP LOCKED
), expired AS (
    UPDATE merchant_media_uploads u SET state='expired', validation_lease=NULL
    FROM locked l WHERE ((u.state='reserved' AND u.expires_at<=sqlc.arg(now_at)::timestamptz)
        OR (u.state IN ('queued','publishing') AND (u.validation_deadline<=sqlc.arg(now_at)::timestamptz OR u.validation_attempts>=8)
            AND (u.state='queued' OR u.validation_leased_until<=sqlc.arg(now_at)::timestamptz)))
    RETURNING u.body_bytes
), totals AS (SELECT SUM(body_bytes)::bigint AS released FROM expired HAVING count(*)>0)
UPDATE merchant_media_usage m SET allocated_bytes=m.allocated_bytes-t.released FROM totals t;

-- name: StagedMediaForCleanup :many
SELECT (SELECT store_id FROM public.store_identity) AS store_id, id,body_bytes,content_type,source_sha256,state,public_key
FROM merchant_media_uploads
WHERE state IN ('ready','rejected','expired','canceled') AND NOT staging_cleaned
  AND expires_at + interval '60 seconds' <= sqlc.arg(now_at)::timestamptz
  AND validation_leased_until <= sqlc.arg(now_at)::timestamptz
ORDER BY expires_at, id LIMIT 20;

-- name: MarkMediaStagesCleaned :exec
UPDATE merchant_media_uploads u SET staging_cleaned=true
FROM (SELECT unnest(sqlc.arg(ids)::uuid[]) AS id, unnest(sqlc.arg(expected_states)::text[]) AS state) AS cleaned
WHERE u.id=cleaned.id AND u.state=cleaned.state;
