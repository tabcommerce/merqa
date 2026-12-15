-- name: RecordDirectoryTheme :one
INSERT INTO theme_catalog_entries(id,handle,name,description,image_url,demo_url,generation)
SELECT @id::uuid,@handle::text,@name::text,@description::text,@image_url::text,@demo_url::text,@generation::bigint
WHERE NOT EXISTS (SELECT 1 FROM external_app_directory WHERE sequence > @generation::bigint)
ON CONFLICT (id) DO UPDATE SET
 name=excluded.name,description=excluded.description,image_url=excluded.image_url,
 demo_url=excluded.demo_url,generation=excluded.generation,updated_at=now()
WHERE theme_catalog_entries.generation <= excluded.generation AND theme_catalog_entries.handle=excluded.handle
RETURNING id;

-- name: RecordDirectoryRelease :execrows
INSERT INTO theme_catalog_releases(id,entry_id,sequence,version,notes,manifest_digest,package_object_id,request_hash)
VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING;

-- name: SelectDirectoryRelease :one
UPDATE theme_catalog_entries e SET current_release_id=r.id,listed=true
FROM theme_catalog_releases r
WHERE e.id= @entry_id AND r.entry_id=e.id AND r.id= @release_id AND r.version= @version
 AND r.sequence= @sequence AND r.request_hash= @request_hash AND r.manifest_digest= @manifest_digest
RETURNING e.id;

-- name: RecordDirectoryFiles :execrows
INSERT INTO theme_catalog_release_files(entry_id,release_id,path,sha256,size)
SELECT @entry_id::uuid,@release_id::uuid,f.path,f.sha256,f.size
FROM (SELECT unnest(@paths::text[]) AS path,unnest(@hashes::bytea[]) AS sha256,unnest(@sizes::integer[]) AS size) f
WHERE CASE WHEN @use_objects::boolean THEN
 EXISTS (SELECT 1 FROM theme_content_objects o WHERE o.kind='objects' AND o.sha256=f.sha256 AND o.size=f.size AND o.verified AND NOT o.retiring)
ELSE f.path LIKE 'assets/%' OR EXISTS (
 SELECT 1 FROM theme_blobs b WHERE b.sha256=f.sha256 AND octet_length(b.body)=f.size)
END;

-- name: VerifiedThemePackage :one
SELECT id FROM theme_content_objects WHERE id=$1 AND kind='packages' AND verified AND NOT retiring
 AND sqlc.arg(lease_end)::timestamptz>clock_timestamp() FOR UPDATE;
