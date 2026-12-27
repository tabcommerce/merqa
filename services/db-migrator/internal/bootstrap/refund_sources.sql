-- A payment command identifies a money posting, not a stock decision.
-- Only posted credits or source-linked pending and written-off units can
-- consume the cancellation or shipment allowance of that exact refund.
, restock_requests AS (
 SELECT order_id,response->>'Command' AS command,
        count(*)=1 AND bool_and(status IN ('prepared','completed') AND response->'Restock'='true'::jsonb) AS requested,
        (array_agg(response->'Lines'))[1] AS items
 FROM commerce.order_operation_receipts WHERE action='order.refund.request'
 GROUP BY order_id,response->>'Command'
), reservations AS (
 SELECT order_id,command_id::text AS command,line_id::text AS item,
        owner_id::text AS owner,location_id::text AS location,quantity::numeric AS qty,false AS written_off
 FROM commerce.stock_restock_pending
 UNION ALL
 -- Keep malformed receipts in the review set instead of failing a cast
 -- or dropping the row when the evidence array is missing.
 SELECT r.order_id,r.response->>'command_id',l->>'line_id',l->>'owner_id',l->>'location_id',
        CASE WHEN r.status='saved' AND jsonb_typeof(l->'quantity')='number' THEN (l->>'quantity')::numeric END,true
 FROM commerce.order_operation_receipts r LEFT JOIN LATERAL jsonb_array_elements(
    CASE WHEN jsonb_typeof(r.response->'lines')='array' THEN r.response->'lines' END
 ) l ON true
 WHERE r.action='order.operation' AND r.response->>'action'='refund-restock'
   AND r.response->>'decision'='write_off'
), reservation_lines AS (
 SELECT s.*,r.id AS refund_id,a.line_id,
        sum(s.qty) OVER (PARTITION BY s.order_id,s.item,s.owner,s.location) AS held,
        count(*) OVER (PARTITION BY s.order_id,s.command,s.item,s.owner,s.location) AS copies
 FROM reservations s LEFT JOIN commerce.order_refunds r
   ON r.order_id=s.order_id AND r.ledger_refund_id::text=s.command AND r.restocked IS FALSE
 LEFT JOIN commerce.order_refund_allocations a
   ON a.order_id=s.order_id AND a.refund_id=r.id AND a.line_id::text=s.item AND a.quantity>0
), deferred_stock AS (
 SELECT order_id,refund_id,line_id,sum(qty) AS qty
 FROM reservation_lines GROUP BY order_id,refund_id,line_id
), source_lines AS (
 SELECT a.order_id,a.line_id,a.cancelled_qty AS unsent,
        a.quantity-a.matched_return_qty-a.cancelled_qty AS sent,
        CASE WHEN r.restocked THEN a.quantity-a.matched_return_qty
             ELSE coalesce(d.qty,0) END AS allowed,d.qty AS reserved,
        -- Verify each stock claim before pooling quantities. Older requests
        -- can omit Lines; the payment and order lines are checked separately.
        r.ledger_refund_id IS NOT NULL AND (r.restocked OR d.qty IS NOT NULL) AND
          (i.requested IS NOT TRUE OR (i.items IS NOT NULL AND NOT i.items @>
            jsonb_build_array(jsonb_build_object('LineID',a.line_id,'Quantity',a.quantity)))) AS unauthorized
 FROM commerce.order_refund_allocations a JOIN commerce.order_refunds r
   ON (r.order_id,r.id)=(a.order_id,a.refund_id)
 LEFT JOIN restock_requests i ON i.order_id=r.order_id AND i.command=r.ledger_refund_id::text
 LEFT JOIN deferred_stock d ON (d.order_id,d.refund_id,d.line_id)=(a.order_id,a.refund_id,a.line_id)
 WHERE a.quantity>0
), source_budget AS (
 SELECT order_id,line_id,sum(least(allowed,unsent)) AS unsent,
        sum(least(allowed,sent)) AS sent,sum(allowed) AS total
 FROM source_lines GROUP BY order_id,line_id
), source_invalid AS (
 SELECT s.order_id FROM reservation_lines s
 WHERE s.line_id IS NULL OR s.qty IS NULL OR s.qty<=0 OR trunc(s.qty)<>s.qty OR s.copies<>1
   OR s.held>coalesce((
      SELECT sum(p.refund_unshipped+p.refund_shipped) FROM commerce.order_fulfillment_plans p
      WHERE p.order_id=s.order_id AND p.line_id=s.line_id AND p.owner_id::text=s.owner
        AND p.location_id::text=s.location
   ),0)
 UNION
 SELECT order_id FROM reservation_lines GROUP BY order_id,command
 HAVING bool_or(written_off)<>bool_and(written_off)
 UNION
 -- A price or shipping adjustment has no physical line to credit.
 SELECT r.order_id FROM commerce.order_refunds r
 WHERE r.ledger_refund_id IS NOT NULL AND r.restocked AND NOT EXISTS (
   SELECT FROM commerce.order_refund_allocations a
   WHERE (a.order_id,a.refund_id)=(r.order_id,r.id) AND a.quantity>0
 )
 UNION
 SELECT order_id FROM source_lines WHERE unauthorized OR reserved>unsent+sent
 UNION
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
 WHERE credited.unsent>x.unsent OR credited.sent>x.sent OR credited.unsent+credited.sent>x.total
    OR u.cancelled_qty+greatest(u.shipped_qty,u.received_qty)>u.quantity
    OR u.matched_return_qty>u.received_qty
    OR u.shipped_refund_qty+u.received_qty+a.outstanding>greatest(u.shipped_qty,u.received_qty)
)
