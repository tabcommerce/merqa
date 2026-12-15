-- name: MediaObjectBytes :one
-- Multiple library entries and the publication receipt can name one object.
-- Reject the whole sample if any key lacks a reliable stored length.
WITH receipts AS (
    SELECT storage_key COLLATE "C" AS object_key, size_bytes AS bytes
    FROM commerce.media_files WHERE storage_key <> ''
    UNION ALL
    SELECT public_key, body_bytes FROM public.merchant_media_uploads WHERE state = 'ready'
    UNION ALL
    SELECT 'fonts/' || encode(f.sha256, 'hex'), f.size
    FROM public.font_faces f JOIN public.font_families a ON a.id = f.family_id
    WHERE a.scope = 'store'
), objects AS (
    SELECT object_key, min(bytes) AS size,
           count(bytes) = count(*) AND min(bytes) > 0 AND min(bytes) = max(bytes) AS valid
    FROM receipts GROUP BY object_key
)
SELECT (coalesce(sum(size), 0) +
        (SELECT coalesce(sum(actual_bytes), 0) FROM commerce.review_media_uploads WHERE state = 'ready'))::bigint AS total
FROM objects
HAVING count(*) FILTER (WHERE valid IS NOT TRUE) = 0;
