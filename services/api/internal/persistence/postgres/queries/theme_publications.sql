-- name: RecordThemeOrigin :exec
INSERT INTO theme_origins(theme_id,source_theme_id,source_revision_id) VALUES($1,$2,$3);

-- name: GetThemeOrigin :one
SELECT * FROM theme_origins WHERE theme_id=$1;

-- name: PinThemePublication :exec
WITH prior AS (
 SELECT revision_id FROM theme_publication_pins WHERE slot='current' AND revision_id<>sqlc.arg(revision_id)::uuid
), previous AS (
 INSERT INTO theme_publication_pins(slot,revision_id)
 SELECT 'previous',revision_id FROM prior
 ON CONFLICT(slot) DO UPDATE SET revision_id=EXCLUDED.revision_id RETURNING revision_id
)
INSERT INTO theme_publication_pins(slot,revision_id)
SELECT 'current',sqlc.arg(revision_id)::uuid WHERE (SELECT count(*) FROM previous)>=0
ON CONFLICT(slot) DO UPDATE SET revision_id=EXCLUDED.revision_id;

-- name: ThemeIsPublicationPinned :one
SELECT (EXISTS(SELECT 1 FROM theme_publication_pins p JOIN theme_revisions r ON r.id=p.revision_id WHERE r.theme_id=$1) OR EXISTS(SELECT 1 FROM theme_schedules WHERE theme_id=$1 AND state='pending'))::boolean AS pinned;

-- name: GetThemePublication :one
SELECT * FROM theme_publications WHERE id=$1;

-- name: CreateThemePublication :one
INSERT INTO theme_publications(id,theme_id,revision_id,previous_revision_id,theme_version,request_hash)
VALUES($1,$2,$3,$4,$5,$6) RETURNING *;

-- name: CurrentMainRevision :one
SELECT r.* FROM themes t JOIN theme_revisions r ON r.theme_id=t.id AND r.theme_version=t.version WHERE t.role='main';

-- name: EraseThemePublicationPins :exec
DELETE FROM theme_publication_pins;

-- name: GetThemeDeletionReview :one
SELECT t.id,t.role,t.version,
 COALESCE((SELECT id FROM themes live WHERE live.role='main'),'00000000-0000-0000-0000-000000000000'::uuid)::uuid AS current_main_id,
 COALESCE((SELECT id FROM theme_schedules s WHERE s.theme_id=t.id AND s.state='pending'),'00000000-0000-0000-0000-000000000000'::uuid)::uuid AS schedule_id
FROM themes t WHERE t.id=$1;

-- name: ReleasePreviousThemePin :exec
DELETE FROM theme_publication_pins p USING theme_revisions r
WHERE r.id=p.revision_id AND r.theme_id=$1 AND p.slot='previous';
