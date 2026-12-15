-- name: LockDueBuyerDraft :one
-- A parent waiting only for object deletion must not starve another draft.
SELECT r.source_id,r.id FROM commerce.review_records r WHERE r.draft_expires_at<=now()
 AND (r.purchase_binding IS NOT NULL OR NOT EXISTS (
    SELECT FROM commerce.review_media_uploads u WHERE u.source_id=r.source_id AND u.review_id=r.id)
 OR EXISTS (SELECT FROM commerce.review_media_uploads u WHERE u.source_id=r.source_id AND u.review_id=r.id
    AND (u.state IN ('reserved','queued','validating','ready') OR (u.staging_cleaned AND (u.actual_sha256 IS NULL OR u.output_cleaned)))))
ORDER BY r.draft_expires_at,r.id LIMIT 1 FOR UPDATE OF r SKIP LOCKED;

-- name: ReleaseDueBuyerDraft :exec
UPDATE commerce.review_records SET purchase_binding=NULL WHERE source_id=$1 AND id=$2 AND draft_expires_at<=now();

-- name: CancelDueDraftMedia :one
-- The same review-level five-photo/one-video limit bounds active rows. Save
-- PUT intent/digest and both GC flags; even a worker lost after PUT is covered.
WITH active AS MATERIALIZED (
 SELECT u.id,CASE WHEN u.state='ready' THEN u.actual_bytes ELSE u.body_bytes END AS charged
 FROM commerce.review_media_uploads u WHERE u.source_id=$1 AND u.review_id=$2
 AND u.state IN ('reserved','queued','validating','ready') FOR UPDATE
), canceled AS (
 UPDATE commerce.review_media_uploads u SET state='canceled',lease_token=NULL,lease_until=NULL,approved_version=0
 FROM active a WHERE u.id=a.id RETURNING a.charged
) SELECT coalesce(sum(charged),0)::bigint AS released FROM canceled;

-- name: PruneCleanDraftMedia :exec
WITH clean AS (
 SELECT u.id FROM commerce.review_media_uploads u WHERE u.source_id=$1 AND u.review_id=$2
 AND u.state IN ('expired','canceled','rejected') AND u.staging_cleaned AND (u.actual_sha256 IS NULL OR u.output_cleaned)
 ORDER BY u.id LIMIT 32
) DELETE FROM commerce.review_media_uploads u USING clean c WHERE u.id=c.id;

-- name: PruneEmptyBuyerDraft :exec
DELETE FROM commerce.review_records r WHERE r.source_id=$1 AND r.id=$2 AND r.draft_expires_at<=now()
 AND NOT EXISTS (SELECT FROM commerce.review_media_uploads u WHERE u.source_id=r.source_id AND u.review_id=r.id);
