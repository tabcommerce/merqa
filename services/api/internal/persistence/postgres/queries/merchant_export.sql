-- name: ExportStoreThemes :many
-- Read only manifest metadata until both the row and unique-byte budgets pass.
SELECT t.id,t.name,t.role,t.version,f.path,f.sha256,f.size
FROM themes t JOIN theme_files f ON f.theme_id=t.id
 ORDER BY t.id,f.path LIMIT sqlc.arg(row_limit)::integer;

-- name: LockThemeBodiesForWrite :exec
SELECT pg_advisory_xact_lock_shared(1464819720);

-- name: LockThemeBodiesForErase :exec
SELECT pg_advisory_xact_lock(1464819720);

-- name: EraseStoreThemes :exec
DELETE FROM themes;

-- name: EraseUnreferencedThemeBodies :exec
DELETE FROM theme_blobs b WHERE NOT EXISTS(SELECT 1 FROM theme_files f WHERE f.sha256=b.sha256)
 AND NOT EXISTS(SELECT 1 FROM starter_release_files r WHERE r.sha256=b.sha256)
 AND NOT EXISTS(SELECT 1 FROM theme_revision_files r WHERE r.sha256=b.sha256)
 AND NOT EXISTS(SELECT 1 FROM theme_upload_files f JOIN theme_uploads u ON u.id=f.operation_id
 WHERE f.sha256=b.sha256 AND f.ready AND u.state IN ('prepared','transferring') AND u.expires_at>now());

-- name: ExportThemeBodies :many
-- Document bodies of an export, once per unique hash.
SELECT b.sha256, b.body FROM theme_blobs b
JOIN (SELECT unnest(@hashes::bytea[]) AS hash, unnest(@sizes::integer[]) AS size) wanted
  ON b.sha256=wanted.hash AND octet_length(b.body)=wanted.size;
