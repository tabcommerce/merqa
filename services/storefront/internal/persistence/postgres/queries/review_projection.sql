-- name: PublicReviewProjection :one
WITH ratings AS (
    SELECT a.rating,count(*) AS n FROM commerce.review_public_records a
    WHERE a.product_id=sqlc.arg(product_id) AND a.parent_id IS NULL
    GROUP BY a.rating
), items AS (
    SELECT r.id,r.product_id,r.reviewer,r.body AS text,r.title,r.rating,r.verified,
           r.created_at,
           coalesce((SELECT jsonb_agg(jsonb_build_object('id',m.media_id,'mime_type',m.content_type,'size',m.actual_bytes) ORDER BY m.media_id)
                FROM commerce.review_public_media m WHERE m.source_id=r.source_id AND m.review_id=r.id),'[]') AS media,
           coalesce((SELECT jsonb_agg(to_jsonb(child) ORDER BY child.id) FROM (
              SELECT c.id,c.body AS text,c.reviewer FROM commerce.review_public_records c
              WHERE c.product_id=r.product_id AND c.parent_id=r.id
              ORDER BY c.id LIMIT 20
           ) child),'[]') AS replies
    FROM commerce.review_public_records r
    WHERE r.product_id=sqlc.arg(product_id) AND r.parent_id IS NULL
      AND (sqlc.arg(stars)::smallint=0 OR r.rating=sqlc.arg(stars))
      AND (NOT sqlc.arg(media_only)::boolean OR EXISTS (SELECT FROM commerce.review_public_media m WHERE m.source_id=r.source_id AND m.review_id=r.id))
    ORDER BY r.created_at DESC,r.id DESC LIMIT 10 OFFSET sqlc.arg(start_at)::integer
)
SELECT coalesce((SELECT jsonb_object_agg(rating,n) FROM ratings WHERE rating>0),'{}'::jsonb)::jsonb AS rating_counts,
       CASE WHEN sqlc.arg(media_only)::boolean THEN (SELECT count(DISTINCT m.review_id) FROM commerce.review_public_media m JOIN commerce.review_public_records r
           ON (r.source_id,r.id)=(m.source_id,m.review_id) WHERE m.product_id=sqlc.arg(product_id) AND (sqlc.arg(stars)::smallint=0 OR r.rating=sqlc.arg(stars)))
           ELSE coalesce((SELECT sum(n) FROM ratings WHERE sqlc.arg(stars)::smallint=0 OR rating=sqlc.arg(stars)),0) END::bigint AS total,
       coalesce((SELECT jsonb_agg(to_jsonb(items) ORDER BY created_at DESC,id DESC) FROM items),'[]'::jsonb)::jsonb AS items;

-- name: PublicReviewMediaObject :one
SELECT m.source_id,m.upload_id,m.review_id,m.content_type,m.actual_bytes,m.actual_sha256
FROM commerce.review_public_media m
JOIN commerce.products p ON p.id=m.product_id
CROSS JOIN public.stores s
WHERE m.media_id=sqlc.arg(media_id)::bigint
  AND p.status='active' AND COALESCE(p.online_store,true) AND NOT s.password_enabled;
