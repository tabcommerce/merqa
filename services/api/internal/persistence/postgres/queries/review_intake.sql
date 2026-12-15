-- name: InsertFileReviewBatch :many
WITH inputs AS MATERIALIZED (
    SELECT v->>'key' AS key,(v->>'product_id')::bigint AS product_id,(v->>'rating')::smallint AS rating,
           v->>'body' AS body,v->>'title' AS title,v->>'author' AS author,v->>'email' AS email,
           (v->>'verified')::boolean AS verified,(v->>'created_at')::timestamptz AS created_at,v->>'reply' AS reply
    FROM jsonb_array_elements(sqlc.arg(batch)::jsonb) AS v
), roots AS (
    INSERT INTO commerce.review_records(source_id,product_id,import_key,rating,body,title,author,author_email,verified,created_at,status)
    SELECT sqlc.arg(source_id)::uuid,x.product_id,x.key,x.rating,x.body,coalesce(x.title,''),x.author,coalesce(x.email,''),coalesce(x.verified,false),x.created_at,sqlc.arg(status)::text
    FROM inputs x ORDER BY x.key
    ON CONFLICT(source_id,import_key) DO NOTHING
    RETURNING source_id,id,import_key,product_id,created_at,version
), replies AS (
    INSERT INTO commerce.review_records(source_id,product_id,parent_id,rating,body,author,merchant_reply,created_at,status)
    SELECT r.source_id,r.product_id,r.id,0,x.reply,'Store',true,r.created_at,'approved'
    FROM roots r JOIN inputs x ON x.key=r.import_key WHERE x.reply<>''
    RETURNING source_id,id,version
)
SELECT r.import_key::text AS key FROM roots r;

-- name: FindImportedReviewKeys :many
SELECT import_key::text AS key,id,product_id FROM commerce.review_records
WHERE source_id=$1 AND import_key=ANY(sqlc.arg(keys)::text[]);

-- name: TryCreateBuyerReview :execrows
INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,body,author,author_email,verified,status)
VALUES($1,$2,sqlc.arg(binding)::text,$3,$4,$5,$6,true,'unapproved')
ON CONFLICT(source_id,product_id,purchase_binding) DO NOTHING;

-- name: LockBuyerReview :one
SELECT id,version,status,(draft_expires_at IS NOT NULL)::boolean AS draft FROM commerce.review_records
WHERE source_id=$1 AND product_id=$2 AND purchase_binding=sqlc.arg(binding)::text AND parent_id IS NULL FOR UPDATE;

-- name: EditBuyerReview :execrows
UPDATE commerce.review_records SET rating=$3,body=$4,status='unapproved',version=version+1
WHERE source_id=$1 AND id=$2 AND version=sqlc.arg(version)::bigint
AND status IN ('unapproved','approved') AND purchase_binding=sqlc.arg(binding)::text AND draft_expires_at IS NULL;

-- name: BuyerReviewAttachments :one
SELECT count(*) FILTER (WHERE state IN ('queued','reserved','validating')) AS pending,
       count(*) FILTER (WHERE state='ready') AS ready,
       count(*) FILTER (WHERE state='ready' AND media_id=ANY(sqlc.arg(selected)::bigint[])) AS matched
FROM commerce.review_media_uploads WHERE source_id=$1 AND review_id=$2;

-- name: ReplaceBuyerReviewAttachments :one
WITH changed AS (
    UPDATE commerce.review_media_uploads SET approved_version=0,
        state=CASE WHEN media_id=ANY(sqlc.arg(selected)::bigint[]) THEN 'ready' ELSE 'canceled' END
    WHERE source_id=$1 AND review_id=$2 AND state='ready'
    RETURNING state,actual_bytes
)
SELECT coalesce(sum(actual_bytes) FILTER (WHERE state='canceled'),0)::bigint AS released FROM changed;

-- name: ResolveReviewImportProducts :many
-- Every product an import reference names: by product or variant ID, else by SKU (the product's or a
-- variant's), else by handle. A variant resolves to its product; the caller refuses a reference that
-- names more than one product.
WITH refs AS MATERIALIZED (
    SELECT (v->>'n')::integer AS n,coalesce((v->>'id')::bigint,0) AS id,coalesce(v->>'sku','') AS sku,coalesce(v->>'handle','') AS handle
    FROM jsonb_array_elements(sqlc.arg(refs)::jsonb) AS v
)
SELECT DISTINCT r.n::integer AS n,p.id AS product_id FROM refs r
JOIN commerce.products p ON (
    (r.id<>0 AND (p.id=r.id OR EXISTS (SELECT FROM commerce.product_variants x WHERE x.product_id=p.id AND x.id=r.id)))
 OR (r.id=0 AND r.sku<>'' AND (p.sku=r.sku OR EXISTS (SELECT FROM commerce.product_variants x WHERE x.product_id=p.id AND x.sku=r.sku)))
 OR (r.id=0 AND r.sku='' AND r.handle<>'' AND p.slug=r.handle))
ORDER BY 1,2;
