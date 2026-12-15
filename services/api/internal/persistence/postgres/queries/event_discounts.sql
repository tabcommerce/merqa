-- name: OrderAllocationPage :many
SELECT a.discount_id AS rule_id, a.order_line_id AS line_id, a.amount_minor
FROM commerce.order_lines l JOIN commerce.order_discount_allocations a ON a.order_line_id=l.id
WHERE l.order_id=sqlc.arg(order_id) AND (a.discount_id,a.order_line_id)>(sqlc.arg(after_rule)::bigint,sqlc.arg(after_line)::bigint)
ORDER BY a.discount_id,a.order_line_id LIMIT sqlc.arg(page_size);
