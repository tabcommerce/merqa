-- name: ImportWooReview :one
WITH changed AS (
 UPDATE commerce.review_records AS r SET body = @body, rating = @rating, verified = @verified,
 status = @status,created_at = @created_at,version=version+1
 WHERE r.source_id = @source_id AND r.id = @target_id::bigint AND r.product_id = @product_id
 AND parent_id IS NULL AND draft_expires_at IS NULL
 RETURNING id
), created AS (
 INSERT INTO commerce.review_records(source_id,product_id,body,rating,verified,status,author,created_at)
 SELECT @source_id,@product_id,@body,@rating,@verified,@status,'',@created_at WHERE @target_id::bigint=0
 RETURNING id
)
SELECT id FROM changed UNION ALL SELECT id FROM created;
