-- name: CreatePreviewSession :one
INSERT INTO preview_sessions (theme_id, token_hash, kind, expires_at, revision_id)
VALUES ( $1, $2, $3, $4, $5)
RETURNING *;

-- name: UpdatePreviewOverlay :one
-- Only a newer sequence replaces the overlay, so a slow request cannot
-- overwrite a later edit.
-- An accepted overlay slides the session 2 hours ahead, never past 12 hours
-- after creation and never shorter than it was.
UPDATE preview_sessions
SET overlay = @overlay, sequence = @sequence,
 -- Support editor previews start with at most 30 minutes and never slide.
 expires_at = CASE WHEN expires_at <= created_at + interval '1 hour' THEN expires_at
 ELSE GREATEST(expires_at, LEAST(created_at + interval '12 hours', now() + interval '2 hours')) END
WHERE id = @id AND kind = 'editor' AND sequence < @sequence AND expires_at > now()
RETURNING sequence;

-- name: GetPreviewSession :one
SELECT * FROM preview_sessions p WHERE p.id = $1 AND p.expires_at > now()
AND NOT EXISTS(SELECT 1 FROM store_exit e WHERE e.phase<>'connected');

-- name: CountActiveThemePreviewsOfKind :one
SELECT count(*) FROM preview_sessions WHERE kind=$1 AND expires_at>now();

-- name: EvictOldestThemePreviewOfKind :execrows
DELETE FROM preview_sessions d WHERE d.id=(
 SELECT o.id FROM preview_sessions o WHERE o.kind=sqlc.arg(kind)::text AND o.expires_at>now()
 ORDER BY o.created_at,o.id LIMIT 1);

-- name: BindCustomDataPreview :execrows
-- A link lives as long as its grant; an editor session keeps its own expiry.
UPDATE preview_sessions SET custom_data_grant=$3,
 expires_at=CASE WHEN kind='link' THEN sqlc.arg(expires_at)::timestamptz ELSE expires_at END
WHERE theme_id=$1 AND id=$2 AND kind IN ('link','editor') AND expires_at>now();
