-- A later stock refund may never use a cancellation from an earlier
-- money-only refund. Pending ledger credits still reserve their source.
, source_budget AS (
 SELECT a.order_id,a.line_id,
        sum(a.cancelled_qty) FILTER (WHERE r.restocked IS DISTINCT FROM false OR r.ledger_refund_id IS NOT NULL) AS unsent,
        sum(a.quantity-a.matched_return_qty-a.cancelled_qty)
          FILTER (WHERE r.restocked IS DISTINCT FROM false OR r.ledger_refund_id IS NOT NULL) AS sent
 FROM commerce.order_refund_allocations a JOIN commerce.order_refunds r
   ON (r.order_id,r.id)=(a.order_id,a.refund_id)
 WHERE a.quantity>0 GROUP BY a.order_id,a.line_id
), source_invalid AS (
 SELECT x.order_id FROM source_budget x JOIN commerce.order_line_fulfillment u USING(order_id,line_id)
 CROSS JOIN LATERAL (
   SELECT sum(p.refund_unshipped) AS unsent,sum(p.refund_shipped) AS sent
   FROM commerce.order_fulfillment_plans p WHERE p.order_id=x.order_id AND p.line_id=x.line_id
 ) credited
 CROSS JOIN LATERAL (
   SELECT coalesce(sum(b.authorized_qty-b.received_qty),0) AS outstanding
   FROM commerce.order_return_lines b JOIN commerce.order_returns r ON (r.order_id,r.id)=(b.order_id,b.return_id)
   WHERE b.order_id=x.order_id AND b.line_id=x.line_id AND r.status IN ('authorized','partial')
 ) a
 WHERE credited.unsent>coalesce(x.unsent,0) OR credited.sent>coalesce(x.sent,0)
    OR u.cancelled_qty+greatest(u.shipped_qty,u.received_qty)>u.quantity
    OR u.matched_return_qty>u.received_qty
    OR u.shipped_refund_qty+u.received_qty+a.outstanding>greatest(u.shipped_qty,u.received_qty)
)
