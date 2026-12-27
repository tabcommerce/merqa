-- name: RefundDiscountBasis :many
SELECT l.id AS line_id,a.discount_id,a.amount_minor,a.refunded_minor,
 round((coalesce(l.total_net,0)+coalesce(l.total_tax,0))*power(10::numeric,o.price_decimals))::bigint AS paid_minor,
 round((coalesce(l.refunded_net,0)+coalesce(l.refunded_tax,0))*power(10::numeric,o.price_decimals))::bigint AS refunded_minor_paid,
 coalesce(o.funds_state='refunded',false)::boolean AS full_refund
FROM commerce.order_line_sales l JOIN commerce.order_discount_allocations a ON a.order_line_id=l.id
JOIN commerce.orders o ON o.id=l.order_id WHERE l.order_id=$1 ORDER BY l.id,a.discount_id;

-- name: SetDiscountRefunds :exec
UPDATE commerce.order_discount_allocations a SET refunded_minor=r.refunded_minor
FROM jsonb_to_recordset(sqlc.arg(updates)::jsonb) AS r(line_id bigint,rule_id bigint,refunded_minor bigint)
WHERE (a.order_line_id,a.discount_id)=(r.line_id,r.rule_id);
