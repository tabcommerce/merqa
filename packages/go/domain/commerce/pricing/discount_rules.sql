-- name: PublishedDiscountRules :many
SELECT d.id, d.revision, d.definition, d.priority, coalesce(d.exclusive_group, '')::text AS exclusive_group,
       d.combinable, coalesce(d.cap_minor, 0)::bigint AS cap_minor, d.method,
       d.expression, d.usage_limit IS NOT NULL OR d.per_customer_limit IS NOT NULL AS needs_eligibility
FROM commerce.discounts d
WHERE d.status = 'active' AND d.starts_at <= @at::timestamptz AND (d.ends_at IS NULL OR d.ends_at >= @at)
  AND (cardinality(d.market_ids)=0 OR d.market_ids && @market_path::text[])
  AND (d.currency IS NULL OR d.currency = @currency::text)
  AND (d.method = 'automatic' OR EXISTS (
        SELECT 1 FROM commerce.discount_codes c WHERE c.discount_id = d.id
          AND c.normalized_code IN (SELECT lower(unnest(@codes::text[])))))
ORDER BY d.id LIMIT 1001;
