-- name: InsertConversionReceipt :execrows
INSERT INTO commerce.conversion_receipts (source_id,category_id,collection_id,original_path)
VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING;

-- name: MatchConversionReceipt :one
SELECT EXISTS (SELECT FROM commerce.conversion_receipts WHERE source_id=$1 AND category_id=$2 AND collection_id=$3 AND original_path=$4);

-- name: ExportConversionReceipts :many
SELECT source_id,category_id,collection_id,original_path FROM commerce.conversion_receipts
WHERE (source_id,category_id) > (sqlc.arg(after_source)::uuid,sqlc.arg(after_category)::bigint)
ORDER BY source_id,category_id LIMIT 500;

-- name: SourceConversionReceipts :many
-- Every category of one source that already became a collection.
SELECT category_id,collection_id,original_path FROM commerce.conversion_receipts
WHERE source_id=$1 ORDER BY category_id;

-- name: ConversionCollection :one
SELECT collection_id FROM commerce.conversion_receipts WHERE source_id=$1 AND category_id=$2;
