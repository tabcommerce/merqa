-- name: RefundDiscountBasis :many
SELECT l.id AS line_id,a.discount_id,a.amount_minor,a.refunded_minor,
 round((coalesce(l.total_net,0)+coalesce(l.total_tax,0))*power(10::numeric,o.price_decimals))::bigint AS paid_minor,
 coalesce(history.refunded,0)::bigint AS refunded_minor_paid, coalesce(o.funds_state='refunded',false)::boolean AS full_refund
FROM commerce.order_lines l JOIN commerce.order_discount_allocations a ON a.order_line_id=l.id
JOIN commerce.orders o ON o.id=l.order_id
LEFT JOIN LATERAL (
 SELECT sum((r.lines->l.id::text->>'net')::bigint +
 coalesce((SELECT sum(t.value::bigint) FROM jsonb_each_text(nullif(r.lines->l.id::text->'taxes','null'::jsonb)) t),0)) AS refunded
 FROM commerce.order_refunds r WHERE r.order_id=o.id AND r.ledger_refund_id IS NOT NULL AND r.lines ? l.id::text
) history ON true
WHERE l.order_id=$1 ORDER BY l.id,a.discount_id;

-- name: SetDiscountRefunds :exec
UPDATE commerce.order_discount_allocations a SET refunded_minor=r.refunded_minor
FROM jsonb_to_recordset(sqlc.arg(updates)::jsonb) AS r(line_id bigint,rule_id bigint,refunded_minor bigint)
WHERE (a.order_line_id,a.discount_id)=(r.line_id,r.rule_id);
