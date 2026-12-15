-- name: HasStarterTheme :one
SELECT EXISTS (SELECT 1 FROM themes WHERE starter_release IS NOT NULL);

-- name: ListThemes :many
SELECT * FROM themes  ORDER BY (role = 'main') DESC, created_at;

-- name: GetTheme :one
SELECT * FROM themes WHERE id = $1;

-- name: LockTheme :one
SELECT * FROM themes WHERE id = $1 FOR UPDATE;

-- name: LockStoreThemes :many
-- Serializes library changes (create, publish, delete) per store.
SELECT * FROM themes  ORDER BY id FOR UPDATE;

-- name: CreateTheme :one
INSERT INTO themes (name, role, starter_release, starter_version,catalog_entry_id,catalog_release_id) VALUES ($1,$2,$3,$4,$5,$6) RETURNING *;

-- name: InsertStarterRelease :execrows
-- 1 when this call recorded the release, 0 when it already existed.
-- Concurrent inserts can conflict on either the digest or the digest/version unique index.
INSERT INTO starter_releases (digest, version) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: InsertStarterReleaseFiles :exec
INSERT INTO starter_release_files (digest, path, sha256, size)
SELECT @digest::bytea, unnest(@paths::text[]), unnest(@sha256s::bytea[]), unnest(@sizes::integer[]);

-- name: ListStarterReleaseFiles :many
SELECT path, sha256 FROM starter_release_files WHERE digest = $1 ORDER BY path;

-- name: RenameTheme :one
UPDATE themes SET name = $2, updated_at = now() WHERE id = $1 RETURNING *;

-- name: DeleteTheme :execrows
DELETE FROM themes WHERE id = $1 AND role <> 'main';

-- name: SetThemeRole :one
UPDATE themes SET role = $2, updated_at = now() WHERE id = $1 RETURNING *;

-- name: BumpThemeVersion :one
UPDATE themes SET version = version + 1, updated_at = now() WHERE id = $1 RETURNING *;

-- name: ListThemeFiles :many
SELECT path, sha256, size FROM theme_files WHERE theme_id = $1 ORDER BY path;

-- name: ListThemeDocuments :many
-- Bodies of every non-asset file; assets live in the asset store.
SELECT f.path, f.sha256, b.body
FROM theme_files f
JOIN theme_blobs b ON b.sha256 = f.sha256
WHERE f.theme_id = $1
ORDER BY f.path;

-- name: InsertBlobs :exec
INSERT INTO theme_blobs (sha256, body)
SELECT unnest(@sha256s::bytea[]), unnest(@bodies::bytea[])
ON CONFLICT (sha256) DO NOTHING;

-- name: UpsertThemeFiles :exec
INSERT INTO theme_files (theme_id, path, sha256, size)
SELECT @theme_id::uuid, unnest(@paths::text[]), unnest(@sha256s::bytea[]), unnest(@sizes::integer[])
ON CONFLICT (theme_id, path) DO UPDATE SET sha256 = EXCLUDED.sha256, size = EXCLUDED.size;

-- name: DeleteThemeFiles :exec
DELETE FROM theme_files WHERE theme_id = @theme_id AND path = ANY(@paths::text[]);

-- name: CopyThemeFiles :exec
INSERT INTO theme_files (theme_id, path, sha256, size)
SELECT @to_theme_id::uuid, path, sha256, size FROM theme_files
WHERE theme_id = @from_theme_id::uuid;

-- name: NotifyThemeChanged :exec
-- Delivered when the transaction commits (architecture §4.5).
SELECT pg_notify('theme_changed', @payload::text);
