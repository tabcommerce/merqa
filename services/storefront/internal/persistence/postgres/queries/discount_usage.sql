-- name: InsertDiscountClaim :execrows
INSERT INTO commerce.discount_redemptions(discount_id,order_id,code_id,customer_key)
VALUES(sqlc.arg(discount_id),sqlc.arg(order_id),NULLIF(sqlc.arg(code_id)::bigint,0),sqlc.arg(customer_key))
ON CONFLICT(discount_id,order_id) DO NOTHING;

-- name: EnsureDiscountUsage :exec
INSERT INTO commerce.discount_usage(discount_id) VALUES($1) ON CONFLICT DO NOTHING;

-- name: IncrementDiscountUsage :execrows
UPDATE commerce.discount_usage u SET used=u.used+1 FROM commerce.discounts d
WHERE u.discount_id=sqlc.arg(discount_id) AND d.id=u.discount_id AND d.revision=sqlc.arg(revision)
 AND d.status='active' AND (d.usage_limit IS NULL OR u.used<d.usage_limit);

-- name: DiscountCustomerOverLimit :one
SELECT EXISTS(SELECT 1 FROM commerce.discounts d WHERE d.id=sqlc.arg(discount_id)
 AND d.per_customer_limit IS NOT NULL AND d.per_customer_limit < (
 SELECT COUNT(*) FROM commerce.discount_redemptions r WHERE r.discount_id=d.id AND r.customer_key=sqlc.arg(customer_key)
 AND r.status='claimed'))::boolean;

-- name: InsertDiscountAllocations :exec
INSERT INTO commerce.order_discount_allocations(order_line_id,discount_id,amount_minor,occupied_quantity,is_gift)
SELECT line_id,rule_id,amount_minor,occupied_quantity,is_gift FROM jsonb_to_recordset(sqlc.arg(entries)::jsonb)
AS a(line_id bigint,rule_id bigint,amount_minor bigint,occupied_quantity bigint,is_gift boolean);
