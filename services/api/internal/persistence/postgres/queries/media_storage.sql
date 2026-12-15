-- name: MerchantMediaStorage :one
SELECT * FROM public.media_storage_settings WHERE singleton;

-- name: StageMerchantMediaStorage :execrows
INSERT INTO public.media_storage_settings AS current
 (revision, backend, endpoint, region, bucket, public_base_url, path_style, sealed_credentials, sealing_key_id, state)
SELECT @revision::uuid, @backend::text, @endpoint::text, @region::text, @bucket::text, @public_base_url::text, @path_style::boolean,
 @sealed_credentials::bytea, nullif(@sealing_key_id::text,''), 'copying'
WHERE @expected::uuid = '00000000-0000-0000-0000-000000000000' OR EXISTS (
 SELECT FROM public.media_storage_settings WHERE revision = @expected)
ON CONFLICT(singleton) DO UPDATE SET revision=excluded.revision, backend=excluded.backend,
 endpoint=excluded.endpoint, region=excluded.region, bucket=excluded.bucket, public_base_url=excluded.public_base_url,
 path_style=excluded.path_style, sealed_credentials=excluded.sealed_credentials, sealing_key_id=excluded.sealing_key_id,
 state='copying', copy_cursor='', verified_at=now(),
 previous=CASE WHEN current.state='active' THEN to_jsonb(current)-'previous' ELSE current.previous END
WHERE current.revision = @expected AND current.state<>'copying';

-- name: FenceFirstMediaCopy :exec
LOCK TABLE commerce.media_files IN SHARE MODE;

-- name: MerchantMediaCopyProgress :one
SELECT count(DISTINCT storage_key)::bigint AS queued,
 count(DISTINCT storage_key) FILTER (WHERE storage_key COLLATE "C" <= @cursor_key::text)::bigint AS scanned
FROM commerce.media_files WHERE storage_key <> '';
