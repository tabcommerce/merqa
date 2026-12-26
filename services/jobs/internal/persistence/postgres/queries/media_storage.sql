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
)
UPDATE commerce.media_files f SET url=hrefs.href,
 preview_url=CASE WHEN coalesce(f.preview_url,'')='' THEN f.preview_url ELSE hrefs.href END
FROM hrefs WHERE f.storage_key=hrefs.storage_key;

-- name: PendingMediaCopy :one
SELECT revision FROM public.media_storage_settings WHERE state='copying';
