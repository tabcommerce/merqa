-- name: LockThemeStore :one
-- Required before creating the first theme as well as subsequent library edits.
SELECT singleton FROM stores WHERE singleton FOR NO KEY UPDATE;

-- name: RecordThemeRevision :one
INSERT INTO theme_revisions(theme_id,theme_version,predecessor_id,actor_id,source,digest,starter_release,starter_version,catalog_entry_id,catalog_release_id)
SELECT t.id,t.version,
 (SELECT id FROM theme_revisions r WHERE r.theme_id=t.id ORDER BY theme_version DESC LIMIT 1),
 sqlc.narg(actor_id)::uuid,@source::text,
 sha256(COALESCE((SELECT string_agg(convert_to(f.path,'UTF8') || decode('00','hex') || f.sha256,''::bytea ORDER BY f.path COLLATE "C") FROM theme_files f WHERE f.theme_id=t.id),''::bytea)),
 t.starter_release,t.starter_version,t.catalog_entry_id,t.catalog_release_id
FROM themes t WHERE t.id=sqlc.arg(theme_id)::uuid
RETURNING *;

-- name: SnapshotThemeRevisionFiles :exec
INSERT INTO theme_revision_files(revision_id,path,sha256,size)
SELECT r.id,f.path,f.sha256,f.size
FROM theme_revisions r JOIN theme_files f ON f.theme_id=r.theme_id
WHERE r.id=$1;

-- name: ListThemeRevisions :many
SELECT * FROM theme_revisions WHERE theme_id=$1 ORDER BY theme_version DESC LIMIT 50;

-- name: GetThemeRevision :one
SELECT * FROM theme_revisions WHERE id=$1;

-- name: ListThemeRevisionFiles :many
SELECT f.path,f.sha256,f.size,b.body FROM theme_revision_files f
LEFT JOIN theme_blobs b ON b.sha256=f.sha256
WHERE f.revision_id=$1 ORDER BY f.path COLLATE "C";

-- name: ThemeRevisionManifest :many
SELECT path,sha256,size FROM theme_revision_files WHERE revision_id=$1 ORDER BY path COLLATE "C";

-- name: ThemeRevisionFile :one
SELECT f.path,f.sha256,f.size,b.body FROM theme_revision_files f
LEFT JOIN theme_blobs b ON b.sha256=f.sha256
WHERE f.revision_id=$1 AND f.path=$2;

-- name: CopyRevisionFiles :exec
INSERT INTO theme_files(theme_id,path,sha256,size)
SELECT sqlc.arg(theme_id)::uuid,path,sha256,size FROM theme_revision_files
WHERE revision_id=sqlc.arg(revision_id)::uuid;

-- name: CanonicalCurrentThemeFiles :many
SELECT f.path,f.sha256,f.size FROM theme_revisions r
JOIN theme_revision_files f ON f.revision_id=r.id
WHERE r.theme_id=$1 AND r.theme_version=$2 ORDER BY f.path;
