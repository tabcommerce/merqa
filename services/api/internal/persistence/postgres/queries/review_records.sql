-- name: ReviewCustomerEmail :one
SELECT r.author_email FROM commerce.review_records r
WHERE r.source_id=(SELECT store_id FROM public.store_identity) AND r.id=$1 AND r.parent_id IS NULL AND r.draft_expires_at IS NULL
AND NOT EXISTS(SELECT FROM store_exit e);

-- name: LockReviewRoot :one
SELECT version,product_id,status FROM commerce.review_records
WHERE source_id=$1 AND id=$2 AND parent_id IS NULL AND draft_expires_at IS NULL FOR UPDATE;

-- name: ReadPrivateReviewMedia :one
-- The route authorizes the reader: a signed-in member reads any submitted review's attachment
-- (empty binding); a buyer reads only attachments of the review their verified purchase owns.
SELECT u.id,u.source_id,u.review_id,u.content_type,u.actual_bytes,u.actual_sha256
FROM commerce.review_media_uploads u JOIN commerce.review_records r ON (r.source_id,r.id)=(u.source_id,u.review_id)
JOIN stores s ON s.singleton
WHERE u.source_id=sqlc.arg(source_id) AND u.media_id=sqlc.arg(media_id)::bigint AND u.state='ready'
  AND NOT s.edge_paused AND NOT s.billing_paused AND s.suspended_at IS NULL
  AND NOT EXISTS (SELECT FROM store_exit e)
  AND NOT EXISTS (SELECT FROM merchant_media_retention m WHERE m.state<>'active')
  AND ((sqlc.arg(binding)::text='' AND r.draft_expires_at IS NULL)
    OR (sqlc.arg(binding)::text<>'' AND u.review_id=sqlc.arg(review_id) AND r.purchase_binding=sqlc.arg(binding)::text
      AND (r.draft_expires_at IS NULL OR r.draft_expires_at>clock_timestamp())));

-- name: ReadReviewReceipt :one
SELECT fingerprint,result FROM commerce.review_moderation_receipts
WHERE source_id=$1 AND review_id=$2 AND operation_key=$3;

-- name: SaveReviewReceipt :exec
INSERT INTO commerce.review_moderation_receipts(source_id,review_id,operation_key,fingerprint,result) VALUES($1,$2,$3,$4,$5);

-- name: ModerateReviewRoot :exec
UPDATE commerce.review_records SET status=$3,version=version+1 WHERE source_id=$1 AND id=$2;

-- name: ApproveReadyReviewMedia :exec
UPDATE commerce.review_media_uploads SET approved_version=$3 WHERE source_id=$1 AND review_id=$2 AND state='ready';

-- name: DetachReadyReviewMedia :one
UPDATE commerce.review_media_uploads SET approved_version=0,state='canceled' WHERE source_id=$1 AND review_id=$2 AND media_id=sqlc.arg(media_id)::bigint AND state='ready' RETURNING actual_bytes;

-- name: CreateMerchantReply :one
INSERT INTO commerce.review_records(source_id,product_id,parent_id,body,author,rating,status,merchant_reply)
VALUES($1,$2,$3,$4,'Store',0,'approved',true) RETURNING id;

-- name: ChangeMerchantReply :execrows
UPDATE commerce.review_records SET body=CASE WHEN sqlc.arg(deleting)::boolean THEN body ELSE sqlc.arg(body) END,
    status=CASE WHEN sqlc.arg(deleting)::boolean THEN 'trash' ELSE status END,version=version+1
WHERE source_id=sqlc.arg(source_id) AND parent_id=sqlc.arg(parent_id)::bigint AND id=sqlc.arg(reply_id) AND status='approved' AND merchant_reply;

-- name: ReviewAdminPage :one
WITH matches AS NOT MATERIALIZED (
    SELECT r.* FROM commerce.review_records r WHERE r.source_id=sqlc.arg(source_id) AND r.parent_id IS NULL AND r.draft_expires_at IS NULL
      AND (sqlc.arg(review_id)::bigint=0 OR r.id=sqlc.arg(review_id))
      AND (sqlc.arg(product_id)::bigint=0 OR r.product_id=sqlc.arg(product_id))
      AND (sqlc.arg(stars)::smallint=0 OR r.rating=sqlc.arg(stars))
      AND (sqlc.arg(search)::text='' OR strpos(lower(r.author),lower(sqlc.arg(search)))>0 OR strpos(lower(r.title),lower(sqlc.arg(search)))>0 OR strpos(lower(r.body),lower(sqlc.arg(search)))>0)
      AND ((sqlc.arg(status_filter)::text='all' AND (sqlc.arg(include_all_statuses)::boolean OR sqlc.arg(review_id)<>0 OR r.status IN ('approved','unapproved'))) OR r.status=sqlc.arg(status_filter))
      AND (NOT sqlc.arg(media_only)::boolean OR EXISTS(SELECT FROM commerce.review_media_uploads u WHERE u.source_id=r.source_id AND u.review_id=r.id AND u.state='ready'))
), ratings AS (
   SELECT a.rating,count(*) AS n FROM commerce.review_records a WHERE a.source_id=sqlc.arg(source_id)
     AND a.product_id=sqlc.arg(product_id) AND a.status='approved' AND a.parent_id IS NULL AND a.rating>0 GROUP BY a.rating
), page AS (
   SELECT r.id,r.product_id,r.author AS reviewer,r.title,r.body AS text,r.rating,r.verified,(r.author_email<>'') AS customer,
          r.status,r.version::text AS version,r.created_at,coalesce((SELECT jsonb_agg(jsonb_build_object('id',u.media_id,'mime_type',u.content_type,'size',u.actual_bytes) ORDER BY u.media_id)
          FROM commerce.review_media_uploads u WHERE u.source_id=r.source_id AND u.review_id=r.id AND u.state='ready'),'[]') AS media,
          coalesce((SELECT jsonb_agg(to_jsonb(reply) ORDER BY reply.id) FROM (SELECT c.id,c.created_at,c.body AS text,c.author AS reviewer FROM commerce.review_records c
             WHERE c.source_id=r.source_id AND c.parent_id=r.id AND c.status='approved' ORDER BY c.id LIMIT 20) reply),'[]') AS replies
   FROM matches r ORDER BY r.created_at DESC,r.id DESC LIMIT sqlc.arg(page_size)::integer OFFSET sqlc.arg(start_at)::integer
)
SELECT (SELECT count(*) FROM matches)::bigint AS total,coalesce((SELECT jsonb_agg(to_jsonb(page) ORDER BY created_at DESC,id DESC) FROM page),'[]'::jsonb)::jsonb AS items,
       coalesce((SELECT jsonb_object_agg(rating,n) FROM ratings),'{}'::jsonb)::jsonb AS rating_counts,
       coalesce((SELECT sum(rating*n)::float8 / sum(n)::float8 FROM ratings),0)::float8 AS average;
