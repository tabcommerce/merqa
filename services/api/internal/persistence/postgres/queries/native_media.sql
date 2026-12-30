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
            SELECT x.id,'product' AS kind,x.title FROM commerce.product_media pm
            JOIN commerce.products x ON x.id=pm.product_id WHERE pm.media_id=p.id
            UNION ALL SELECT e.id,e.kind,e.title FROM commerce.content_entries e WHERE e.image_id=p.id
            UNION ALL SELECT c.id,'collection',c.title FROM commerce.collections c WHERE c.image_id=p.id
            UNION ALL SELECT b.id,'brand',b.name FROM commerce.product_brands b WHERE b.image_id=p.id
            UNION ALL SELECT 0,'brand_settings',b.field FROM commerce.store_brand_media b WHERE b.media_id=p.id
            UNION ALL SELECT 0,'theme','' WHERE EXISTS (SELECT FROM commerce.theme_media t WHERE t.media_id=p.id)
            UNION ALL SELECT 0,'private','' WHERE EXISTS (
               SELECT FROM commerce.swatch_media sm WHERE sm.media_id=p.id
               UNION ALL SELECT FROM commerce.metafield_media mm WHERE mm.media_id=p.id)
) ref
)) ORDER BY p.pos),'[]'::jsonb)::jsonb AS items FROM page p;

-- name: UpdateMediaMetadata :execrows
UPDATE commerce.media_files SET name=sqlc.arg(name)::text,alt_text=sqlc.arg(alt_text)::text,version=version+1,updated_at=now()
WHERE id = @file_id AND version = @expected_version;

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

-- name: ReserveMediaOperation :execrows
-- Give the deleting request first claim after commit. A crash before the
-- synchronous unlink makes the generation eligible for automatic recovery.
INSERT INTO commerce.media_cleanup AS c(storage_key,storage_revision,backend,generation,operation,lease,lease_until,retry_at)
VALUES (@storage_key::text,@storage_revision::uuid,@backend::text,@generation::uuid,@operation::text,@generation::uuid,
 CASE WHEN @operation::text='upload' THEN now()+interval '5 minutes' ELSE now() END,
 now()+interval '5 seconds')
ON CONFLICT(storage_key) DO NOTHING;

-- name: ClaimMediaCleanup :one
UPDATE commerce.media_cleanup SET lease = @lease::uuid,lease_until=now()+interval '5 minutes',attempts=attempts+1
WHERE generation = @generation::uuid AND review_reason='' AND lease_until<=now() AND (@manual::boolean OR retry_at<=now())
RETURNING *;

-- name: NextMediaCleanupDeadline :one
SELECT greatest(lease_until,retry_at)::timestamptz AS due_at
FROM commerce.media_cleanup WHERE review_reason=''
ORDER BY greatest(lease_until,retry_at) LIMIT 1;

-- name: NextMediaCleanup :many
SELECT generation FROM commerce.media_cleanup WHERE review_reason='' AND lease_until<=now() AND retry_at<=now() ORDER BY retry_at LIMIT 10;

-- name: FinishMediaOperation :execrows
DELETE FROM commerce.media_cleanup WHERE generation = @generation::uuid AND lease = @lease::uuid;

-- name: FailMediaCleanup :exec
UPDATE commerce.media_cleanup SET lease_until=now(), retry_at=now()+interval '1 minute'*(1<<least(attempts,10))
WHERE generation = @generation::uuid AND lease = @lease::uuid;

-- name: PendingMediaCleanup :one
SELECT EXISTS (SELECT FROM commerce.media_cleanup WHERE generation = @generation::uuid);

-- name: PendingThemeMedia :many
SELECT DISTINCT f.sha256,f.size FROM commerce.theme_media m JOIN public.theme_files f USING(theme_id,path)
WHERE m.media_id IS NULL ORDER BY f.sha256 LIMIT 16;

-- name: ResolveThemeMedia :exec
SELECT commerce.resolve_theme_media(doc) FROM unnest(@bodies::bytea[]) AS files(doc);

-- name: RequireMediaCleanupReview :execrows
UPDATE commerce.media_cleanup SET review_reason = @reason::text,lease_until=now()
WHERE generation = @generation::uuid AND lease = @lease::uuid AND review_reason='';

-- name: ListMediaCleanupReviews :many
SELECT * FROM commerce.media_cleanup
WHERE review_reason<>'' AND generation > @after_id::uuid ORDER BY generation LIMIT 100;

-- name: GetMediaCleanupReview :one
SELECT * FROM commerce.media_cleanup WHERE generation = @generation::uuid AND lease = @lease::uuid AND review_reason<>'';

-- name: RequeueMediaCleanup :execrows
UPDATE commerce.media_cleanup SET review_reason='',attempts=0,retry_at=now(),lease_until=now()
WHERE generation = @generation::uuid AND lease = @lease::uuid AND review_reason<>'';

-- name: RetainMediaCleanup :execrows
DELETE FROM commerce.media_cleanup WHERE generation = @generation::uuid AND lease = @lease::uuid AND review_reason<>'';
