CREATE OR REPLACE FUNCTION commerce.classify_refund_units() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 IF TG_OP='UPDATE' THEN
  RAISE EXCEPTION 'posted refund units are immutable' USING ERRCODE='23514';
 ELSIF NEW.matched_return_qty IS NOT NULL OR NEW.cancelled_qty IS NOT NULL THEN
  RETURN NEW;
 ELSIF NEW.quantity=0 THEN
  NEW.matched_return_qty:=0;
  NEW.cancelled_qty:=0;
 ELSE
  SELECT least(NEW.quantity,u.received_qty-u.matched_return_qty),
         CASE WHEN u.virtual THEN NEW.quantity ELSE u.pending_qty END
  INTO STRICT NEW.matched_return_qty,NEW.cancelled_qty
  FROM commerce.order_line_fulfillment u WHERE u.order_id=NEW.order_id AND u.line_id=NEW.line_id;
  NEW.cancelled_qty:=least(NEW.quantity-NEW.matched_return_qty,NEW.cancelled_qty);
 END IF;
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION commerce.reserve_refund_stock(target_order bigint,target_line bigint,wanted integer)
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

DROP FUNCTION commerce.refund_unit_split(bigint,bigint,integer);
