-- previous-release: cd04ce74c88096db4006a64112032db829653d94
-- The two writers hold the order lock. Classify against the same snapshot
-- before posting the allocation or reserving any warehouse deduction.
CREATE FUNCTION commerce.refund_unit_split(target_order bigint,target_line bigint,wanted integer)
RETURNS TABLE(matched integer,cancelled integer,shipped integer,pending integer)
LANGUAGE sql STABLE SET search_path=pg_catalog,pg_temp AS $$
 SELECT m.qty,c.qty,wanted-m.qty-c.qty,u.pending_qty
 FROM commerce.order_line_fulfillment u
 CROSS JOIN LATERAL (
   SELECT coalesce(sum(b.authorized_qty-b.received_qty),0) AS outstanding
   FROM commerce.order_return_lines b JOIN commerce.order_returns r
     ON (r.order_id,r.id)=(b.order_id,b.return_id)
   WHERE b.order_id=u.order_id AND b.line_id=u.line_id AND r.status IN ('authorized','partial')
 ) a
 CROSS JOIN LATERAL (SELECT least(wanted,u.received_qty-u.matched_return_qty) AS qty) m
 CROSS JOIN LATERAL (SELECT least(wanted-m.qty,CASE WHEN u.virtual THEN wanted ELSE u.pending_qty END) AS qty) c
 WHERE u.order_id=target_order AND u.line_id=target_line
   AND wanted BETWEEN 0 AND u.quantity-u.refunded_qty-a.outstanding
   AND m.qty>=0
   AND wanted-m.qty-c.qty+u.shipped_refund_qty+u.received_qty+a.outstanding
       <=greatest(u.shipped_qty,u.received_qty)
$$;
REVOKE ALL ON FUNCTION commerce.refund_unit_split(bigint,bigint,integer) FROM PUBLIC;

-- A previously miscredited shipment requires physical reconciliation.
-- Never rewrite a merchant's balance or waive an existing authorization.
DO $$
BEGIN
 IF EXISTS (
  SELECT FROM (SELECT DISTINCT order_id,line_id FROM commerce.order_refund_allocations WHERE quantity>0) x
  JOIN commerce.order_line_fulfillment u USING(order_id,line_id)
  CROSS JOIN LATERAL (
    SELECT sum(p.refund_unshipped) AS unsent,sum(p.refund_shipped) AS sent
    FROM commerce.order_fulfillment_plans p WHERE p.order_id=u.order_id AND p.line_id=u.line_id
  ) credited
  WHERE credited.unsent>u.cancelled_qty OR credited.sent>u.shipped_refund_qty
     OR u.cancelled_qty+greatest(u.shipped_qty,u.received_qty)>u.quantity
     OR NOT EXISTS (SELECT FROM commerce.refund_unit_split(u.order_id,u.line_id,0))
 ) THEN
  RAISE EXCEPTION 'Reconcile conflicting refund sources, warehouse credits and outstanding returns before upgrading';
 END IF;
END $$;

CREATE OR REPLACE FUNCTION commerce.classify_refund_units() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='UPDATE' THEN
  RAISE EXCEPTION 'posted refund units are immutable' USING ERRCODE='23514';
 ELSIF NEW.matched_return_qty IS NOT NULL OR NEW.cancelled_qty IS NOT NULL THEN
  -- Restore supplies the frozen partition independently of event order.
  RETURN NEW;
 ELSIF NEW.quantity=0 THEN
  NEW.matched_return_qty:=0;
  NEW.cancelled_qty:=0;
 ELSE
  SELECT s.matched,s.cancelled INTO STRICT NEW.matched_return_qty,NEW.cancelled_qty
  FROM commerce.refund_unit_split(NEW.order_id,NEW.line_id,NEW.quantity) s;
 END IF;
 RETURN NEW;
END $$;

-- Cancel unbacked slots first. Only the remaining cancellations can credit
-- unsent stock. An unused allowance never rolls into another pool or refund.
CREATE OR REPLACE FUNCTION commerce.reserve_refund_stock(target_order bigint,target_line bigint,wanted integer)
RETURNS TABLE(owner_id bigint,location_id bigint,units integer)
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE split record; deducted integer;
BEGIN
 SELECT * INTO STRICT split FROM commerce.refund_unit_split(target_order,target_line,wanted);
 SELECT coalesce(l.deducted_qty,0) INTO STRICT deducted
 FROM commerce.order_lines l WHERE l.order_id=target_order AND l.id=target_line;
 IF deducted<=0 THEN RETURN; END IF;
 FOR owner_id,location_id,units IN
 WITH plans AS (
  SELECT p.position,p.location_id,p.quantity-p.refund_unshipped AS capacity,p.refund_shipped,
   coalesce(sum(p.quantity-p.refund_unshipped) OVER
    (PARTITION BY p.location_id ORDER BY p.position ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING),0) AS prior
  FROM commerce.order_fulfillment_plans p
  WHERE p.order_id=target_order AND p.line_id=target_line AND p.owner_id IS NOT NULL
   AND p.location_id IS NOT NULL AND NOT coalesce(p.backorder,false)
 ), slots AS (
  SELECT p.position,p.capacity-least(p.capacity,greatest(0,s.qty-p.prior)) AS unsent,
   greatest(0,least(p.capacity,s.qty-p.prior)-p.refund_shipped-greatest(0,s.reserved-p.prior)) AS sent
  FROM plans p CROSS JOIN LATERAL (
    SELECT coalesce(sum(l.quantity),0) AS qty,coalesce(sum(r.qty),0) AS reserved
    FROM commerce.order_fulfillment_lines l JOIN commerce.order_fulfillments h
       ON (h.order_id,h.id)=(l.order_id,l.fulfillment_id)
    CROSS JOIN LATERAL (
      SELECT sum(CASE WHEN a.status IN ('authorized','partial') THEN b.authorized_qty ELSE b.received_qty END) AS qty
      FROM commerce.order_return_lines b JOIN commerce.order_returns a ON a.id=b.return_id
      WHERE b.order_id=l.order_id AND b.line_id=l.line_id AND b.fulfillment_id=l.fulfillment_id
    ) r
    WHERE l.order_id=target_order AND l.line_id=target_line AND h.status IS DISTINCT FROM 'reversed'
     AND h.location_id=p.location_id
  ) s
 ), limits AS (
  SELECT greatest(0,split.cancelled-greatest(0,split.pending-sum(s.unsent))) AS unsent,
         split.shipped AS sent FROM slots s
 ), take AS (
  SELECT s.position,
    greatest(0,least(s.unsent,b.unsent+s.unsent-sum(s.unsent) OVER w))::int AS unsent,
    greatest(0,least(s.sent,b.sent+s.sent-sum(s.sent) OVER w))::int AS sent
  FROM slots s CROSS JOIN limits b WINDOW w AS (ORDER BY s.position)
 ), posted AS (
  UPDATE commerce.order_fulfillment_plans p
  SET refund_unshipped=p.refund_unshipped+t.unsent,refund_shipped=p.refund_shipped+t.sent
  FROM take t WHERE p.order_id=target_order AND p.position=t.position AND t.unsent+t.sent>0
  RETURNING p.owner_id,p.location_id,t.unsent+t.sent AS qty
 )
 SELECT p.owner_id,p.location_id,p.qty FROM posted p
 LOOP
  deducted:=deducted-units;
  IF deducted<0 THEN
   RAISE EXCEPTION 'Refund exceeds warehouse deductions' USING ERRCODE='23514';
  END IF;
  RETURN NEXT;
 END LOOP;
END $$;
