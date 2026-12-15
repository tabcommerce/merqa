-- name: GetThemeUpload :one
SELECT * FROM theme_uploads WHERE id=$1;

-- name: CountActiveThemeUploads :one
SELECT count(*) FROM theme_uploads WHERE state IN ('prepared','transferring') AND expires_at>now();

-- name: CreateThemeUpload :one
INSERT INTO theme_uploads(id,source_theme_id,target_theme_id,base_revision_id,target_base_version,digest,request_hash)
VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING *;

-- name: InsertThemeUploadFiles :exec
INSERT INTO theme_upload_files(operation_id,path,kind,sha256,size,ready)
SELECT @operation_id::uuid,unnest(@paths::text[]),unnest(@kinds::text[]),unnest(@hashes::bytea[]),unnest(@sizes::integer[]),unnest(@ready::boolean[]);

-- name: ThemeUploadFiles :many
SELECT * FROM theme_upload_files WHERE operation_id=$1 ORDER BY path COLLATE "C";

-- name: ThemeUploadContent :many
SELECT f.*, CASE WHEN sqlc.arg(include_bodies)::boolean THEN b.body ELSE NULL::bytea END AS body
FROM theme_upload_files f LEFT JOIN theme_blobs b ON b.sha256=f.sha256 AND sqlc.arg(include_bodies)::boolean
WHERE f.operation_id=sqlc.arg(operation_id)::uuid ORDER BY f.path COLLATE "C";

-- name: OwnedThemeHashes :many
SELECT f.sha256,f.size,(f.path LIKE 'assets/%')::boolean AS asset FROM theme_files f WHERE f.sha256=ANY(@hashes::bytea[])
UNION SELECT r.sha256,r.size,(r.path LIKE 'assets/%')::boolean AS asset FROM theme_revision_files r WHERE r.sha256=ANY(@hashes::bytea[]);

-- name: ReadyThemeUploadHash :exec
UPDATE theme_upload_files SET ready=true,staged=true WHERE operation_id=$1 AND sha256=$2;

-- name: SetThemeUploadState :one
UPDATE theme_uploads SET state=$2,updated_at=now() WHERE id=$1 RETURNING *;

-- name: CompleteThemeUpload :one
UPDATE theme_uploads SET state='committed',revision_id=$2,committed_version=$3,updated_at=now()
WHERE id=$1 RETURNING *;

-- name: LatestThemeRevision :one
SELECT * FROM theme_revisions WHERE theme_id=$1 ORDER BY theme_version DESC LIMIT 1;

-- name: ReplaceThemeUploadManifest :exec
DELETE FROM theme_files WHERE theme_id=$1;

-- name: CreateUnpublishedThemeUpload :one
INSERT INTO theme_uploads(id,unpublished_name,proposed_theme_id,digest,request_hash)
VALUES($1,$2,gen_random_uuid(),$3,$4) RETURNING *;

-- name: CreateUploadedUnpublishedTheme :one
INSERT INTO themes(id,name,role) VALUES($1,$2,'unpublished') RETURNING *;

-- name: CompleteUnpublishedThemeUpload :one
UPDATE theme_uploads SET state='committed',target_theme_id=proposed_theme_id,revision_id=$2,committed_version=$3,updated_at=now()
WHERE id=$1 RETURNING *;
