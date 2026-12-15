-- name: ReleaseExpiredBuyerBinding :exec
UPDATE commerce.review_records SET purchase_binding=NULL
WHERE source_id=$1 AND product_id=$2 AND purchase_binding=sqlc.arg(binding)::text
 AND draft_expires_at<=clock_timestamp();

-- name: RevokeBuyerDraft :exec
UPDATE commerce.review_records SET purchase_binding=NULL,draft_expires_at=least(draft_expires_at,clock_timestamp())
WHERE source_id=$1 AND product_id=$2 AND purchase_binding=sqlc.arg(binding)::text
 AND id=sqlc.arg(review_id) AND draft_expires_at IS NOT NULL;

-- name: TryCreateBuyerDraft :exec
INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,body,author,draft_expires_at)
VALUES(sqlc.arg(source_id)::uuid,sqlc.arg(product_id)::bigint,sqlc.arg(binding)::text,0,'','',clock_timestamp()+interval '1 hour')
ON CONFLICT(source_id,product_id,purchase_binding) DO NOTHING;

-- name: FindBuyerDraft :one
SELECT id,draft_expires_at FROM commerce.review_records WHERE source_id=$1 AND product_id=$2
 AND purchase_binding=sqlc.arg(binding)::text AND draft_expires_at>clock_timestamp();

-- name: SubmittedBuyerProducts :many
SELECT product_id FROM commerce.review_records WHERE source_id=$1
 AND purchase_binding=sqlc.arg(binding)::text AND product_id=ANY(sqlc.arg(products)::bigint[])
 AND parent_id IS NULL AND draft_expires_at IS NULL ORDER BY product_id;

-- name: FindDraftAttachmentID :one
SELECT media_id::bigint FROM commerce.review_media_uploads WHERE source_id=$1 AND review_id=$2 AND id=$3;

-- name: ConvertBuyerDraft :execrows
UPDATE commerce.review_records SET draft_expires_at=NULL,rating=sqlc.arg(rating),body=sqlc.arg(body),author=sqlc.arg(author),
 author_email=sqlc.arg(author_email),verified=true,version=1,created_at=clock_timestamp()
WHERE source_id=$1 AND product_id=$2 AND id=$3 AND purchase_binding=sqlc.arg(binding)::text
 AND draft_expires_at>clock_timestamp();

-- name: MatchBuyerDraftAttachments :many
SELECT u.media_id FROM commerce.review_media_uploads u
JOIN stores s ON s.singleton
WHERE u.source_id=$1 AND u.review_id=$2 AND u.state='ready' AND u.media_id=ANY(sqlc.arg(selected)::bigint[])
 AND NOT s.billing_paused AND NOT s.edge_paused AND s.suspended_at IS NULL
 AND NOT EXISTS (SELECT FROM store_exit e)
 AND NOT EXISTS (SELECT FROM merchant_media_retention m WHERE m.state<>'active')
FOR SHARE OF s;

-- name: CancelUnselectedDraftAttachments :one
WITH active AS MATERIALIZED (
 SELECT u.id,CASE WHEN u.state='ready' THEN u.actual_bytes ELSE u.body_bytes END AS charged
 FROM commerce.review_media_uploads u WHERE u.source_id=$1 AND u.review_id=$2
 AND u.state IN ('reserved','queued','validating','ready') AND NOT (u.media_id=ANY(sqlc.arg(selected)::bigint[])) FOR UPDATE
), canceled AS (
 UPDATE commerce.review_media_uploads u SET state='canceled',lease_token=NULL,lease_until=NULL,approved_version=0
 FROM active a WHERE u.id=a.id RETURNING a.charged
) SELECT coalesce(sum(charged),0)::bigint AS released FROM canceled;

-- name: FindBuyerReviewRoot :one
-- The buyer's review of a product, written or still a live draft, by the purchase that owns it.
SELECT id FROM commerce.review_records WHERE source_id=$1 AND product_id=$2
 AND purchase_binding=sqlc.arg(binding)::text AND parent_id IS NULL
 AND (draft_expires_at IS NULL OR draft_expires_at>clock_timestamp());

-- name: ListBuyerReviewAttachments :many
-- IDs are taken from the Storefront's proved purchase rows.
SELECT review_id, media_id, content_type, actual_bytes
FROM commerce.review_media_uploads
WHERE source_id=$1 AND review_id=ANY(sqlc.arg(review_ids)::bigint[]) AND state='ready'
ORDER BY review_id, media_id;
