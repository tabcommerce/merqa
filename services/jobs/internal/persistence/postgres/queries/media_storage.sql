-- name: ExitMediaStorage :many
SELECT to_jsonb(s)::jsonb AS settings FROM public.media_storage_settings s;

-- name: CopyingMediaStorage :one
SELECT * FROM public.media_storage_settings WHERE revision = @revision AND state='copying';

-- name: NextMediaCopy :one
SELECT storage_key::text, mime_type::text, size_bytes::bigint, sha256 FROM commerce.media_files
WHERE storage_key COLLATE "C" > @cursor_key::text ORDER BY storage_key COLLATE "C", id LIMIT 1;

-- name: AdvanceMediaCopy :execrows
UPDATE public.media_storage_settings SET copy_cursor = @next_key WHERE revision = @revision AND state='copying' AND copy_epoch = @epoch AND copy_cursor = @cursor_key;

-- name: FailMediaCopy :execrows
UPDATE public.media_storage_settings SET state='failed' WHERE revision = @revision AND state='copying' AND copy_epoch = @epoch AND copy_cursor = @cursor_key;

-- name: ActivateMediaCopy :execrows
UPDATE public.media_storage_settings SET state='active',previous=NULL WHERE revision = @revision AND state='copying'
AND copy_epoch = @epoch AND copy_cursor = @cursor_key AND NOT EXISTS (SELECT FROM commerce.media_files WHERE storage_key COLLATE "C" > @cursor_key::text);

-- name: PublishMerchantMediaURLs :exec
-- Local library keys may contain arbitrary UTF-8 filenames. Encode bytes
-- exactly as the S3 request signer does, preserving directory separators.
WITH keys AS (
 SELECT DISTINCT storage_key,convert_to(CASE WHEN sqlc.arg(local_volume)::boolean THEN regexp_replace(storage_key,'^media/[^/]+/','media/') ELSE storage_key END,'UTF8') AS octets FROM commerce.media_files WHERE storage_key <> ''
), hrefs AS (
 SELECT storage_key,sqlc.arg(base_url)::text || '/' || (
   SELECT string_agg(CASE WHEN chr(byte_value) ~ '^[A-Za-z0-9._~/-]$' THEN chr(byte_value)
                     ELSE '%' || upper(lpad(to_hex(byte_value),2,'0')) END,'' ORDER BY pos)
   FROM generate_series(0,length(octets)-1) AS pos
   CROSS JOIN LATERAL (SELECT get_byte(octets,pos) AS byte_value) b
 ) AS href FROM keys
), media_refs AS MATERIALIZED (
 SELECT f.id::text AS media_id, f.url AS old_url, h.href FROM commerce.media_files f
 JOIN hrefs h USING(storage_key) WHERE h.href IS DISTINCT FROM f.url
), update_product_images AS (
 UPDATE commerce.products p SET images=(
  SELECT jsonb_agg(CASE WHEN r.media_id IS NULL THEN item.image
      ELSE jsonb_set(item.image,'{src}',to_jsonb(r.href)) END ORDER BY item.pos)
  FROM jsonb_array_elements(p.images) WITH ORDINALITY AS item(image,pos)
  LEFT JOIN media_refs r ON r.media_id=item.image->>'id' AND r.old_url=item.image->>'src'
 )
 WHERE EXISTS (
  SELECT FROM jsonb_array_elements(CASE WHEN jsonb_typeof(p.images)='array' THEN p.images ELSE '[]' END) AS e(image)
  JOIN media_refs r ON r.media_id=e.image->>'id' AND r.old_url=e.image->>'src'
 )
), update_product_variants_image AS (
 UPDATE commerce.product_variants v SET image=jsonb_set(v.image,'{src}',to_jsonb(r.href))
 FROM media_refs r WHERE r.media_id=v.image->>'id' AND r.old_url=v.image->>'src'
), update_product_brands_image AS (
 UPDATE commerce.product_brands v SET image=jsonb_set(v.image,'{src}',to_jsonb(r.href))
 FROM media_refs r WHERE r.media_id=v.image->>'id' AND r.old_url=v.image->>'src'
), update_collections_image AS (
 UPDATE commerce.collections v SET image=jsonb_set(v.image,'{src}',to_jsonb(r.href))
 FROM media_refs r WHERE r.media_id=v.image->>'id' AND r.old_url=v.image->>'src'
), update_content_entries_image AS (
 UPDATE commerce.content_entries v SET image=jsonb_set(v.image,'{src}',to_jsonb(r.href))
 FROM media_refs r WHERE r.media_id=v.image->>'id' AND r.old_url=v.image->>'src'
)
UPDATE commerce.media_files f SET url=hrefs.href,
 preview_url=CASE WHEN coalesce(f.preview_url,'')='' THEN f.preview_url ELSE hrefs.href END
FROM hrefs WHERE f.storage_key=hrefs.storage_key;

-- name: PendingMediaCopy :one
SELECT revision FROM public.media_storage_settings WHERE state='copying';
