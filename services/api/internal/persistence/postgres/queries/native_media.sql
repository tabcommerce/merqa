-- name: ReadMediaLibrary :one
WITH eligible AS (
    SELECT f.* FROM commerce.media_files f WHERE (@file_id::bigint=0 OR f.id = @file_id)
      AND CASE @kind::text WHEN 'image' THEN f.mime_type LIKE 'image/%' WHEN 'video' THEN f.mime_type LIKE 'video/%'
          WHEN 'document' THEN f.mime_type='application/pdf' WHEN 'other' THEN f.mime_type NOT LIKE 'image/%' AND f.mime_type NOT LIKE 'video/%' AND f.mime_type<>'application/pdf' ELSE true END
      AND strpos(lower(concat_ws(' ',f.name,f.filename,f.alt_text)),lower(@search::text))>0
), page AS (
    SELECT f.*,row_number() OVER (ORDER BY CASE WHEN @sort::text='date_asc' THEN created_at END,
          CASE WHEN @sort='name_desc' THEN lower(name) END DESC, CASE WHEN @sort='name_asc' THEN lower(name) END,
          CASE WHEN @sort='date_desc' THEN created_at END DESC,id) AS pos
    FROM eligible f ORDER BY pos LIMIT @page_size::int OFFSET @page_offset::bigint
)
SELECT (SELECT count(*) FROM eligible) AS total, coalesce(jsonb_agg(
    jsonb_build_object('id',p.id,'name',p.name,'filename',p.filename,'mime_type',p.mime_type,'url',p.url,
      'preview_url',p.preview_url,'alt_text',p.alt_text,'size',p.size_bytes,'width',p.width,'height',p.height,
      'created_at',p.created_at,'version',p.version::text,'references',(
         SELECT coalesce(jsonb_agg(to_jsonb(ref) ORDER BY ref.kind,ref.id),'[]') FROM (
            SELECT x.id,'product' AS kind,x.title FROM commerce.products x WHERE (EXISTS(SELECT FROM jsonb_array_elements(x.images) img WHERE img->>'id'=p.id::text)
                OR EXISTS(SELECT FROM commerce.product_variants v WHERE v.product_id=x.id AND v.image->>'id'=p.id::text))
            UNION ALL
            SELECT e.id,e.kind,e.title FROM commerce.content_entries e WHERE e.kind IN ('page','article') AND e.image->>'id'=p.id::text
) ref
)) ORDER BY p.pos),'[]'::jsonb)::jsonb AS items FROM page p;

-- name: UpdateMediaMetadata :execrows
UPDATE commerce.media_files SET name=sqlc.arg(name)::text,alt_text=sqlc.arg(alt_text)::text,version=version+1,updated_at=now()
WHERE id = @file_id AND version = @expected_version;

-- name: SyncMediaAltText :exec
-- Only the file was edited. Keep the referencing records' revisions and timestamps.
WITH media AS (
    SELECT f.id::text AS file_id, to_jsonb(f.alt_text) AS alt
    FROM commerce.media_files f WHERE f.id = @file_id
), products AS (
    UPDATE commerce.products p SET images = (
        SELECT jsonb_agg(CASE WHEN img->>'id' = m.file_id THEN jsonb_set(img, '{alt}', m.alt)
                              ELSE img END ORDER BY pos)
        FROM jsonb_array_elements(p.images) WITH ORDINALITY AS images(img, pos)
    )
    FROM media m WHERE EXISTS (
        SELECT FROM jsonb_array_elements(p.images) img
        WHERE img->>'id' = m.file_id AND img->'alt' IS DISTINCT FROM m.alt
    )
), variants AS (
    UPDATE commerce.product_variants v SET image = jsonb_set(v.image, '{alt}', m.alt)
    FROM media m WHERE v.image->>'id' = m.file_id AND v.image->'alt' IS DISTINCT FROM m.alt
), brands AS (
    UPDATE commerce.product_brands b SET image = jsonb_set(b.image, '{alt}', m.alt)
    FROM media m WHERE b.image->>'id' = m.file_id AND b.image->'alt' IS DISTINCT FROM m.alt
), collections AS (
    UPDATE commerce.collections c SET image = jsonb_set(c.image, '{alt}', m.alt)
    FROM media m WHERE c.image->>'id' = m.file_id AND c.image->'alt' IS DISTINCT FROM m.alt
)
UPDATE commerce.content_entries e SET image = jsonb_set(e.image, '{alt}', m.alt)
FROM media m WHERE e.image->>'id' = m.file_id AND e.image->'alt' IS DISTINCT FROM m.alt;

-- name: DeleteMediaMetadata :one
DELETE FROM commerce.media_files WHERE id = @file_id AND version = @expected_version
RETURNING coalesce(storage_key,'')::text AS storage_key;

-- name: MediaStorageReferenced :one
SELECT EXISTS(SELECT FROM commerce.media_files WHERE storage_key = @storage_key::text) AS referenced;

-- name: InsertNativeMedia :one
WITH locked AS MATERIALIZED (
 SELECT revision,state,previous FROM public.media_storage_settings WHERE singleton FOR UPDATE
), observe_upload AS (
 UPDATE public.media_storage_settings s SET copy_epoch=copy_epoch+1,
 copy_cursor=CASE WHEN sqlc.arg(storage_key)::text COLLATE "C" <= s.copy_cursor COLLATE "C" THEN '' ELSE s.copy_cursor END
 FROM locked WHERE s.singleton AND locked.state='copying'
)
INSERT INTO commerce.media_files AS f(name,filename,mime_type,storage_key,url,preview_url,size_bytes,sha256,width,height,idempotency_key)
SELECT sqlc.arg(name)::text,sqlc.arg(filename)::text,sqlc.arg(mime_type)::text,sqlc.arg(storage_key)::text,sqlc.arg(url)::text,sqlc.arg(preview_url)::text,sqlc.arg(size_bytes)::bigint,
       sqlc.arg(sha)::bytea,sqlc.arg(width)::int,sqlc.arg(height)::int,nullif(sqlc.arg(intent)::text,'')
WHERE coalesce((SELECT CASE WHEN state='active' THEN revision ELSE (previous->>'revision')::uuid END FROM locked),
 '00000000-0000-0000-0000-000000000000'::uuid) = sqlc.arg(storage_revision)::uuid
ON CONFLICT(idempotency_key) DO UPDATE SET idempotency_key=excluded.idempotency_key
WHERE f.sha256=excluded.sha256 AND f.filename=excluded.filename AND f.mime_type=excluded.mime_type
RETURNING id;

-- name: NativeMediaUsage :one
SELECT coalesce(sum(size_bytes),0)::bigint FROM commerce.media_files;

-- name: NativeMediaFile :one
-- The uploaded file an Admin /media/{sha256}/{filename} URL names: the row decides the object, never the path.
SELECT coalesce(f.mime_type,'')::text AS mime_type, coalesce(f.storage_key,'')::text AS storage_key,
       coalesce(f.size_bytes,0)::bigint AS size_bytes
FROM commerce.media_files f
WHERE f.sha256 = sqlc.arg(sha256)::bytea AND f.filename = sqlc.arg(filename)::text
ORDER BY f.id LIMIT 1;
