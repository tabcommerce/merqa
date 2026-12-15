-- name: UpdatePreviewObjectOverlay :one
WITH valid AS (
 SELECT id FROM theme_content_objects
 WHERE id=sqlc.narg(object_id)::uuid AND kind='objects' AND verified AND NOT retiring
 AND sqlc.arg(lease_end)::timestamptz>clock_timestamp()
 FOR UPDATE
)
UPDATE preview_sessions p
SET overlay='{}'::jsonb, sequence=sqlc.arg(sequence)::bigint,
 -- Support editor previews start with at most 30 minutes and never slide.
 expires_at=CASE WHEN p.expires_at <= p.created_at + interval '1 hour' THEN p.expires_at
 ELSE GREATEST(p.expires_at, LEAST(p.created_at+interval '12 hours', clock_timestamp()+interval '2 hours')) END,
 overlay_object_id=(SELECT id FROM valid),
 overlay_object_sequence=CASE WHEN sqlc.narg(object_id)::uuid IS NOT NULL THEN sqlc.arg(sequence)::bigint END
WHERE p.id=sqlc.arg(session_id)::uuid
 AND p.kind='editor' AND p.sequence<sqlc.arg(sequence)::bigint AND p.expires_at>clock_timestamp()
 AND (sqlc.narg(object_id)::uuid IS NULL OR EXISTS(SELECT 1 FROM valid))
 AND NOT EXISTS(SELECT 1 FROM store_exit e WHERE e.phase<>'connected')
RETURNING p.sequence;

-- name: ResolveThemeContent :many
SELECT id,sha256,size FROM theme_content_objects
WHERE kind='objects' AND sha256=ANY(@hashes::bytea[]) AND verified AND NOT retiring;

-- name: ReserveThemeContentBatch :many
INSERT INTO theme_content_objects(id,kind,sha256,size,protected_until)
SELECT v.id,@kind::text,v.sha256,v.size,clock_timestamp()+interval '2 minutes'
FROM (SELECT unnest(@ids::uuid[]) AS id,unnest(@hashes::bytea[]) AS sha256,unnest(@sizes::bigint[]) AS size) v ORDER BY v.sha256
ON CONFLICT(kind,sha256) DO UPDATE SET
 protected_until=GREATEST(theme_content_objects.protected_until,EXCLUDED.protected_until),candidate_at=NULL
WHERE NOT theme_content_objects.retiring AND theme_content_objects.size=EXCLUDED.size
RETURNING id,sha256,verified,protected_until;

-- name: VerifyThemeContentBatch :execrows
-- Rows are locked in sha256 order, the order ReserveThemeContentBatch callers
-- use, so concurrent stagers of overlapping sets cannot deadlock.
WITH v AS (SELECT unnest(@object_ids::uuid[]) AS id,unnest(@lease_ends::timestamptz[]) AS lease_end),
locked AS (
 SELECT o.id FROM theme_content_objects o JOIN v ON v.id=o.id
 WHERE NOT o.retiring AND v.lease_end>clock_timestamp()
 ORDER BY o.kind,o.sha256 FOR UPDATE OF o
)
UPDATE theme_content_objects o SET verified=true FROM locked WHERE o.id=locked.id;

-- name: ProtectThemeContentForRead :many
UPDATE theme_content_objects SET protected_until=GREATEST(protected_until,clock_timestamp()+interval '2 minutes'),candidate_at=NULL
WHERE kind='objects' AND sha256=ANY(@hashes::bytea[]) AND verified AND NOT retiring
RETURNING id,sha256,size;
