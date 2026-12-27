-- name: InsertDiscountClaim :execrows
-- The order trigger links guest checkouts to profiles before this statement.
INSERT INTO commerce.discount_redemptions(discount_id,order_id,code_id,subject_id)
SELECT sqlc.arg(discount_id)::bigint,o.id,NULLIF(sqlc.arg(code_id)::bigint,0),c.discount_subject_id
FROM commerce.orders o LEFT JOIN commerce.customers c ON c.id=o.customer_id
WHERE o.id=sqlc.arg(order_id)::bigint AND o.order_state NOT IN ('failed','cancelled')
ON CONFLICT(discount_id,order_id) DO NOTHING;

-- name: DiscountClaimMatches :one
SELECT EXISTS(SELECT FROM commerce.discount_redemptions r
 WHERE r.discount_id=sqlc.arg(discount_id)::bigint AND r.order_id=sqlc.arg(order_id)::bigint
 AND r.status='claimed' AND r.code_id IS NOT DISTINCT FROM NULLIF(sqlc.arg(code_id)::bigint,0))::boolean;

-- name: EnsureDiscountUsage :exec
INSERT INTO commerce.discount_usage(discount_id) VALUES($1) ON CONFLICT DO NOTHING;

-- name: IncrementDiscountUsage :execrows
UPDATE commerce.discount_usage u SET used=u.used+1 FROM commerce.discounts d
WHERE u.discount_id=sqlc.arg(discount_id) AND d.id=u.discount_id AND d.revision=sqlc.arg(revision)
 AND d.status='active' AND (d.usage_limit IS NULL OR u.used<d.usage_limit);

-- name: DiscountCustomerOverLimit :one
SELECT EXISTS(SELECT FROM commerce.discounts d JOIN commerce.discount_redemptions own
 ON own.discount_id=d.id AND own.order_id=sqlc.arg(order_id)::bigint
 WHERE d.id=sqlc.arg(discount_id)::bigint AND d.per_customer_limit IS NOT NULL AND
 (own.subject_id IS NULL OR EXISTS (
   SELECT FROM commerce.discount_redemptions pending WHERE pending.discount_id=d.id AND pending.status='claimed' AND pending.identity_review)
 OR d.per_customer_limit < (
   SELECT count(*) FROM commerce.discount_redemptions r
   WHERE r.discount_id=d.id AND r.subject_id=own.subject_id AND r.status='claimed')))::boolean;

-- name: InsertDiscountAllocations :exec
INSERT INTO commerce.order_discount_allocations(order_line_id,discount_id,amount_minor,occupied_quantity,is_gift)
SELECT line_id,rule_id,amount_minor,occupied_quantity,is_gift FROM jsonb_to_recordset(sqlc.arg(entries)::jsonb)
AS a(line_id bigint,rule_id bigint,amount_minor bigint,occupied_quantity bigint,is_gift boolean);
