-- name: LockDiscountBatch :one
SELECT b.discount_id,b.total,b.generated,b.prefix,b.length,b.status,d.status AS rule_status
FROM commerce.discount_code_batches b JOIN commerce.discounts d ON d.id=b.discount_id
WHERE b.id=$1 FOR UPDATE OF b;

-- name: FailDiscountBatch :exec
UPDATE commerce.discount_code_batches SET status='failed', failure=$2, updated_at=now() WHERE id=$1;

-- name: InsertBatchCodes :execrows
INSERT INTO commerce.discount_codes(discount_id,batch_id,code)
SELECT sqlc.arg(discount_id)::bigint,sqlc.arg(batch_id)::bigint,unnest(sqlc.arg(codes)::text[]) ON CONFLICT(normalized_code) DO NOTHING;

-- name: AdvanceDiscountBatch :exec
UPDATE commerce.discount_code_batches SET generated=$2,
status=CASE WHEN total=$2 THEN 'completed' ELSE 'running' END, updated_at=now() WHERE id=$1;
