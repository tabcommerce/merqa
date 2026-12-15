-- name: CatalogInstallTarget :one
SELECT e.id,e.name,e.generation,r.id AS release_id,r.version
FROM theme_catalog_entries e JOIN theme_catalog_releases r ON r.entry_id=e.id AND r.id=e.current_release_id
WHERE e.id=$1 AND e.listed
 AND e.generation >= COALESCE((SELECT sequence FROM external_app_directory FOR SHARE),0)
FOR SHARE OF e;

-- name: CopyOfficialThemeFiles :execrows
INSERT INTO theme_files(theme_id,path,sha256,size)
SELECT @theme_id::uuid,f.path,f.sha256,f.size FROM theme_catalog_release_files f
WHERE f.entry_id= @entry_id::uuid AND f.release_id= @release_id::uuid AND CASE WHEN @use_objects::boolean THEN
 EXISTS (SELECT 1 FROM theme_content_objects o WHERE o.kind='objects' AND o.sha256=f.sha256 AND o.size=f.size AND o.verified AND NOT o.retiring)
ELSE f.path LIKE 'assets/%' OR EXISTS (
 SELECT 1 FROM theme_blobs b WHERE b.sha256=f.sha256 AND octet_length(b.body)=f.size)
END;

-- name: OfficialThemeFileCount :one
SELECT count(*) FROM theme_catalog_release_files WHERE entry_id=$1 AND release_id=$2;

-- name: StoreThemeCatalogSources :many
SELECT t.id AS theme_id,e.id AS entry_id,r.id AS release_id,r.version AS installed_version,r.sequence AS installed_sequence,
 current.id AS current_release_id,current.version AS current_version,e.generation,
 e.image_url,e.demo_url,
 (e.listed AND current.sequence>r.sequence)::boolean AS can_update
FROM themes t
JOIN theme_catalog_releases r ON r.entry_id=t.catalog_entry_id AND r.id=t.catalog_release_id
JOIN theme_catalog_entries e ON e.id=r.entry_id
JOIN theme_catalog_releases current ON current.entry_id=e.id AND current.id=e.current_release_id
WHERE (NOT sqlc.arg(single_theme)::boolean OR t.id=sqlc.arg(theme_id)::uuid);

-- name: ListOfficialThemeFiles :many
SELECT path,sha256,size FROM theme_catalog_release_files WHERE entry_id=$1 AND release_id=$2 ORDER BY path;
