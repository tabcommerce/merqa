-- previous-release: 38016ca9a19a68a509be4a78850b87f4fb878f00
-- A stock refund reserves its original warehouse even if a locked or missing
-- balance delays the posting. A receipt is separate evidence of a return.
ALTER TABLE commerce.order_fulfillment_plans
 ADD COLUMN refund_unshipped integer NOT NULL DEFAULT 0,
 ADD COLUMN refund_shipped integer NOT NULL DEFAULT 0,
 ADD CONSTRAINT refund_warehouse_units CHECK (
   refund_unshipped>=0 AND refund_shipped>=0 AND refund_unshipped::bigint+refund_shipped<=quantity
   AND (refund_unshipped+refund_shipped=0 OR
     (owner_id IS NOT NULL AND location_id IS NOT NULL AND NOT coalesce(backorder,false))));

-- Movements identify a balance, not a sale line. Require a unique matching
-- refunded plan. Never recreate warehouse attribution from a line total.
CREATE TEMP TABLE refund_warehouse_history ON COMMIT DROP AS
WITH evidence AS (
 SELECT o.id AS order_id,m.owner_id,m.location_id,m.delta AS qty,m.created_at AS at_time,NULL::bigint AS line_id
 FROM commerce.stock_movements m JOIN commerce.orders o ON o.id::text=m.reference_id
 WHERE m.reference_kind='order' AND m.reason='order_refunded' AND m.delta>0
 UNION ALL
 SELECT p.order_id,p.owner_id,p.location_id,p.quantity,r.created_at,p.line_id
 FROM commerce.stock_restock_pending p JOIN commerce.order_refunds r
  ON r.order_id=p.order_id AND r.ledger_refund_id=p.command_id
 UNION ALL
 SELECT r.order_id,l.owner_id,l.location_id,l.quantity,r.created_at,l.line_id
 FROM commerce.order_operation_receipts r CROSS JOIN LATERAL jsonb_to_recordset(r.response->'lines')
   l(line_id bigint,owner_id bigint,location_id bigint,quantity integer)
 WHERE r.action='order.operation' AND r.response->>'action'='refund-restock' AND r.response->>'decision'='write_off'
)
SELECT e.*,p.matches,p.pos
FROM evidence e CROSS JOIN LATERAL (
 SELECT count(*) AS matches,min(p.position) AS pos
 FROM commerce.order_fulfillment_plans p
 WHERE p.order_id=e.order_id AND p.owner_id=e.owner_id AND p.location_id=e.location_id
 AND NOT coalesce(p.backorder,false) AND (e.line_id IS NULL OR e.line_id=p.line_id)
 AND EXISTS(SELECT FROM commerce.order_refund_allocations a
            WHERE a.order_id=p.order_id AND a.line_id=p.line_id AND a.quantity>0)
) p;

DO $$
BEGIN
 IF EXISTS (SELECT FROM refund_warehouse_history WHERE matches<>1) THEN
  RAISE EXCEPTION 'Reconcile ambiguous historical refund warehouses before upgrading';
 END IF;
END $$;

WITH credited AS (
 SELECT order_id,pos,sum(qty) AS qty,min(at_time) AS first_credit
 FROM refund_warehouse_history GROUP BY order_id,pos
), attributed AS (
 SELECT c.*,greatest(0,c.qty-p.quantity+shipped.qty) AS shipped_qty,
        shipped.prior_qty
 FROM credited c JOIN commerce.order_fulfillment_plans p ON p.order_id=c.order_id AND p.position=c.pos
 CROSS JOIN LATERAL (
  SELECT coalesce(sum(l.quantity),0) AS qty,
         coalesce(sum(l.quantity) FILTER (WHERE h.created_at<=c.first_credit),0) AS prior_qty
  FROM commerce.order_fulfillment_lines l JOIN commerce.order_fulfillments h
   ON (h.order_id,h.id)=(l.order_id,l.fulfillment_id)
  WHERE l.order_id=p.order_id AND l.line_id=p.line_id AND h.location_id=p.location_id
   AND h.status IS DISTINCT FROM 'reversed'
 ) shipped
)
UPDATE commerce.order_fulfillment_plans p
SET refund_unshipped=a.qty-a.shipped_qty,refund_shipped=a.shipped_qty
FROM attributed a WHERE p.order_id=a.order_id AND p.position=a.pos AND a.shipped_qty<=a.prior_qty;

DO $$
BEGIN
 IF EXISTS (
   SELECT FROM refund_warehouse_history h
   JOIN commerce.order_fulfillment_plans p ON p.order_id=h.order_id AND p.position=h.pos
   WHERE p.refund_unshipped+p.refund_shipped=0
 ) OR EXISTS (
   SELECT FROM commerce.order_line_sales l JOIN commerce.orders o ON o.id=l.order_id
   JOIN LATERAL (
    SELECT sum(p.quantity) AS planned,sum(p.refund_unshipped+p.refund_shipped) AS credited
    FROM commerce.order_fulfillment_plans p WHERE p.order_id=l.order_id AND p.line_id=l.id
     AND p.owner_id IS NOT NULL AND NOT coalesce(p.backorder,false)
   ) x ON true
   WHERE l.refunded_qty>0 AND (x.credited>l.refunded_qty OR
    (o.stock_state IN ('reduced','deducted') AND o.order_state IS DISTINCT FROM 'cancelled' AND
     x.planned-coalesce(l.deducted_qty,0) >
      x.credited+coalesce((SELECT sum(r.received_qty) FROM commerce.order_return_lines r WHERE r.line_id=l.id),0)))
 ) THEN
  RAISE EXCEPTION 'Reconcile missing or conflicting refund warehouse evidence before upgrading';
 END IF;
END $$;

-- Called once per refunded line under the order lock by both refund writers.
-- First cancel unsent units. Only the excess can represent shipped goods.
-- A unit reserved by a return cannot also be restocked through a refund.
CREATE FUNCTION commerce.reserve_refund_stock(target_order bigint,target_line bigint,wanted integer)
RETURNS TABLE(owner_id bigint,location_id bigint,units integer)
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE remaining integer;
BEGIN
 SELECT least(wanted,coalesce(l.deducted_qty,0)) INTO remaining
 FROM commerce.order_lines l WHERE l.order_id=target_order AND l.id=target_line;
 IF coalesce(remaining,0)<=0 THEN RETURN; END IF;
 FOR owner_id,location_id,units IN
 WITH slots AS (
  SELECT p.position,p.quantity-p.refund_unshipped-s.qty AS unsent,
         s.qty-p.refund_shipped-s.reserved AS sent
  FROM commerce.order_fulfillment_plans p CROSS JOIN LATERAL (
    SELECT coalesce(sum(l.quantity),0) AS qty,coalesce(sum(r.qty),0) AS reserved
    FROM commerce.order_fulfillment_lines l JOIN commerce.order_fulfillments h
       ON (h.order_id,h.id)=(l.order_id,l.fulfillment_id)
    CROSS JOIN LATERAL (
      SELECT sum(CASE WHEN a.status IN ('authorized','partial') THEN b.authorized_qty ELSE b.received_qty END) AS qty
      FROM commerce.order_return_lines b JOIN commerce.order_returns a ON a.id=b.return_id
      WHERE b.order_id=l.order_id AND b.line_id=l.line_id AND b.fulfillment_id=l.fulfillment_id
    ) r
    WHERE l.order_id=p.order_id AND l.line_id=p.line_id AND h.status IS DISTINCT FROM 'reversed'
     AND h.location_id=p.location_id
  ) s
  WHERE p.order_id=target_order AND p.line_id=target_line AND p.owner_id IS NOT NULL
   AND p.location_id IS NOT NULL AND NOT coalesce(p.backorder,false)
 ), pools AS (
  SELECT s.position,v.shipped,v.qty,
   sum(v.qty) OVER (ORDER BY v.shipped,s.position) AS through_slot
  FROM slots s CROSS JOIN LATERAL (VALUES(false,s.unsent),(true,s.sent)) v(shipped,qty)
  WHERE v.qty>0
 ), take AS (
  SELECT p.position,
   sum(least(p.qty,remaining-(p.through_slot-p.qty))) FILTER(WHERE NOT p.shipped)::int AS unsent,
   sum(least(p.qty,remaining-(p.through_slot-p.qty))) FILTER(WHERE p.shipped)::int AS sent
  FROM pools p WHERE p.through_slot-p.qty<remaining GROUP BY p.position
 ), posted AS (
  UPDATE commerce.order_fulfillment_plans p
  SET refund_unshipped=p.refund_unshipped+coalesce(t.unsent,0),refund_shipped=p.refund_shipped+coalesce(t.sent,0)
  FROM take t WHERE p.order_id=target_order AND p.position=t.position
  RETURNING p.owner_id,p.location_id,coalesce(t.unsent,0)+coalesce(t.sent,0) AS qty
 )
 SELECT p.owner_id,p.location_id,p.qty FROM posted p
 LOOP
  remaining:=remaining-units;
  RETURN NEXT;
 END LOOP;
 IF remaining<>0 THEN
  RAISE EXCEPTION 'Refund requires an unreserved warehouse deduction' USING ERRCODE='23514';
 END IF;
END $$;
REVOKE ALL ON FUNCTION commerce.reserve_refund_stock(bigint,bigint,integer) FROM PUBLIC;
