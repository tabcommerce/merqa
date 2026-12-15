-- name: DueReviewValidationStores :many
SELECT DISTINCT (SELECT store_id FROM public.store_identity) AS store_id FROM commerce.review_media_uploads
WHERE (SELECT store_id FROM public.store_identity)>sqlc.arg(after_store)::uuid AND ((state='queued' AND retry_at<=now()) OR (state='validating' AND lease_until<=now()))
ORDER BY store_id LIMIT 32;

-- name: ClaimReviewMedia :one
WITH candidate AS (
  SELECT u.id FROM commerce.review_media_uploads u WHERE ((u.state='queued' AND u.retry_at<=now()) OR (u.state='validating' AND u.lease_until<=now()))
  ORDER BY u.retry_at,u.id FOR UPDATE SKIP LOCKED LIMIT 1
)
UPDATE commerce.review_media_uploads u SET state='validating',lease_token=sqlc.arg(token)::uuid,
 lease_until=clock_timestamp()+interval '90 seconds',attempts=u.attempts+1
FROM candidate c WHERE u.id=c.id
RETURNING (SELECT store_id FROM public.store_identity) AS store_id,u.id,u.source_id,u.review_id,u.content_type,u.body_bytes,u.source_sha256,u.actual_sha256,u.attempts;

-- name: RecordReviewMediaPutIntent :execrows
UPDATE commerce.review_media_uploads SET actual_bytes=sqlc.arg(size)::bigint,actual_sha256=sqlc.arg(digest)::bytea,
 gc_after=clock_timestamp()+interval '2 minutes'
WHERE id=$1 AND lease_token=sqlc.arg(token)::uuid AND lease_until>clock_timestamp() AND state='validating'
AND (actual_sha256 IS NULL OR (actual_sha256=sqlc.arg(digest)::bytea AND actual_bytes=sqlc.arg(size)::bigint));

-- name: LockReviewMediaWorkerAuthority :one
SELECT r.id AS review_id FROM commerce.review_media_uploads u
JOIN commerce.review_records r ON (r.source_id,r.id)=(u.source_id,u.review_id)
CROSS JOIN stores s
WHERE u.id=$1 AND r.parent_id IS NULL AND r.status IN ('approved','unapproved')
  AND (r.draft_expires_at IS NULL OR (r.draft_expires_at>clock_timestamp() AND r.purchase_binding IS NOT NULL))
  AND NOT s.edge_paused AND NOT s.billing_paused AND s.suspended_at IS NULL
  AND NOT EXISTS (SELECT FROM store_exit e)
  AND u.source_id=(SELECT store_id FROM public.store_identity)
FOR NO KEY UPDATE OF r FOR SHARE OF s;

-- name: BumpReviewVersionForValidatedMedia :execrows
UPDATE commerce.review_records SET version=version+1
WHERE source_id=$1 AND id=$2 AND parent_id IS NULL;

-- name: LockReviewMediaWorkerUsage :one
SELECT allocated_bytes FROM merchant_media_usage FOR UPDATE;

-- name: ReviewMediaWorkerRetentionActive :one
SELECT NOT EXISTS (SELECT FROM merchant_media_retention WHERE state<>'active') AS active;

-- name: FinishReviewMediaLease :execrows
UPDATE commerce.review_media_uploads SET state=sqlc.arg(outcome)::text,lease_token=NULL,lease_until=NULL,
 approved_version=0,retry_at=clock_timestamp()+interval '30 seconds'
WHERE id=$1 AND lease_token=sqlc.arg(token)::uuid AND lease_until>clock_timestamp() AND state='validating';

-- name: SettleReviewMediaUsage :execrows
UPDATE merchant_media_usage SET allocated_bytes=allocated_bytes+sqlc.arg(delta)::bigint;

-- name: PickReviewMediaGarbage :one
WITH candidate AS (
 SELECT u.id FROM commerce.review_media_uploads u WHERE u.state IN ('expired','canceled','rejected','ready')
   AND u.gc_after<=now() AND u.expires_at+interval '60 seconds'<=now()
   AND (NOT u.staging_cleaned OR (u.state<>'ready' AND u.actual_sha256 IS NOT NULL AND NOT u.output_cleaned))
 ORDER BY u.gc_after,u.id FOR UPDATE SKIP LOCKED LIMIT 1
)
UPDATE commerce.review_media_uploads u SET gc_after=now()+interval '2 minutes'
FROM candidate c WHERE u.id=c.id
RETURNING (SELECT store_id FROM public.store_identity) AS store_id,u.id,u.source_id,u.review_id,u.content_type,u.body_bytes,u.source_sha256,u.actual_sha256,u.state,u.staging_cleaned,u.output_cleaned;

-- name: AckReviewMediaGarbage :execrows
UPDATE commerce.review_media_uploads SET staging_cleaned=true,output_cleaned=(state<>'ready')
WHERE id=$1 AND state=sqlc.arg(expected_state)::text;

-- name: ExpireOneReviewReservation :one
WITH candidate AS (
 SELECT u.id FROM commerce.review_media_uploads u WHERE u.state='reserved' AND u.expires_at<=now()
 ORDER BY u.expires_at,u.id FOR UPDATE SKIP LOCKED LIMIT 1
)
UPDATE commerce.review_media_uploads u SET state='expired' FROM candidate c
WHERE u.id=c.id RETURNING u.body_bytes;

-- name: DueReviewCleanupStores :many
-- Select only tenant IDs. Claims recheck the precise row and clock conditions.
(SELECT DISTINCT (SELECT store_id FROM public.store_identity) AS store_id FROM commerce.review_media_uploads u
 WHERE (SELECT store_id FROM public.store_identity)>sqlc.arg(after_store)::uuid AND u.state='reserved' AND u.expires_at<=now()
 ORDER BY store_id LIMIT 32)
UNION
(SELECT DISTINCT (SELECT store_id FROM public.store_identity) AS store_id FROM commerce.review_records r
 WHERE (SELECT store_id FROM public.store_identity)>sqlc.arg(after_store)::uuid AND r.draft_expires_at<=now()
 AND (r.purchase_binding IS NOT NULL OR NOT EXISTS (SELECT FROM commerce.review_media_uploads u
   WHERE (u.source_id,u.review_id)=(r.source_id,r.id))
 OR EXISTS (SELECT FROM commerce.review_media_uploads u
   WHERE (u.source_id,u.review_id)=(r.source_id,r.id)
   AND (u.state IN ('reserved','queued','validating','ready') OR (u.staging_cleaned AND (u.actual_sha256 IS NULL OR u.output_cleaned)))))
 ORDER BY store_id LIMIT 32)
UNION
(SELECT DISTINCT (SELECT store_id FROM public.store_identity) AS store_id FROM commerce.review_media_uploads u
 WHERE sqlc.arg(with_objects)::boolean AND (SELECT store_id FROM public.store_identity)>sqlc.arg(after_store)::uuid
 AND u.state IN ('expired','canceled','rejected','ready') AND u.gc_after<=now() AND u.expires_at<=now()-interval '60 seconds'
 AND (NOT u.staging_cleaned OR (u.state<>'ready' AND u.actual_sha256 IS NOT NULL AND NOT u.output_cleaned))
 ORDER BY store_id LIMIT 32)
ORDER BY store_id LIMIT 32;
