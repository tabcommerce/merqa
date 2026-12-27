-- previous-release: 07e973f48ddb22481ab752f13c2e066269532ade
-- A line refund can settle an earlier receipt, cancel unsent units, or
-- refund units already shipped. Inventory credit is a separate decision.
ALTER TABLE commerce.order_refund_allocations
 ADD COLUMN matched_return_qty integer,
 ADD COLUMN cancelled_qty integer;
CREATE INDEX return_line_receipts ON commerce.order_return_lines(order_id,line_id);

-- Replay only verifiable history. An authorization can straddle the refund:
-- in that case use its individual receipts, never today's received total.
DO $$
DECLARE a record; line bigint; matched bigint; cancelled bigint;
        received bigint; shipped bigint; settle integer; cancel_units integer;
BEGIN
 FOR a IN
  SELECT x.id,x.order_id,x.line_id,x.quantity,r.created_at,l.quantity AS ordered
  FROM commerce.order_refund_allocations x
  JOIN commerce.order_refunds r ON (r.order_id,r.id)=(x.order_id,x.refund_id)
  JOIN commerce.order_lines l ON (l.order_id,l.id)=(x.order_id,x.line_id)
  WHERE x.quantity>0
  ORDER BY x.line_id,r.created_at,r.id
 LOOP
  IF line IS DISTINCT FROM a.line_id THEN
   line:=a.line_id;
   matched:=0;
   cancelled:=0;
  END IF;
  SELECT CASE WHEN bool_and(qty IS NOT NULL) OR count(*)=0 THEN coalesce(sum(qty),0) END
  INTO received FROM (
   SELECT CASE WHEN r.updated_at<a.created_at THEN b.received_qty
               WHEN r.created_at>a.created_at THEN 0
               ELSE (
                 SELECT CASE WHEN sum(i.quantity)=b.received_qty
                                 AND bool_and(i.quantity>0 AND op.created_at<>a.created_at)
                             THEN coalesce(sum(i.quantity) FILTER (WHERE op.created_at<a.created_at),0) END
                 FROM commerce.order_operation_receipts op
                 CROSS JOIN LATERAL jsonb_to_recordset(op.response#>'{receipt,lines}') i(id bigint,quantity integer)
                 WHERE op.order_id=a.order_id AND op.action='order.operation'
                   AND op.response->>'action'='return-receive'
                   AND op.response#>>'{outcome,return_id}'=r.id::text AND i.id=a.line_id
               ) END AS qty
   FROM commerce.order_return_lines b JOIN commerce.order_returns r ON r.id=b.return_id
   WHERE b.order_id=a.order_id AND b.line_id=a.line_id AND b.received_qty>0
  ) receipts;
  SELECT CASE WHEN count(*) FILTER(WHERE f.created_at=a.created_at)=0 THEN coalesce(sum(b.quantity),0) END
  INTO shipped FROM commerce.order_fulfillment_lines b
  JOIN commerce.order_fulfillments f ON (f.order_id,f.id)=(b.order_id,b.fulfillment_id)
  WHERE b.order_id=a.order_id AND b.line_id=a.line_id AND f.created_at<=a.created_at
    AND f.status IS DISTINCT FROM 'reversed';
  IF received IS NULL OR received<matched OR shipped IS NULL OR a.ordered IS NULL THEN
   RAISE EXCEPTION 'Reconcile refund fulfillment sequence for order %, line %',a.order_id,a.line_id;
  END IF;
  settle:=least(a.quantity,received-matched);
  cancel_units:=least(a.quantity-settle,greatest(0,a.ordered-greatest(shipped,received)-cancelled));
  UPDATE commerce.order_refund_allocations SET matched_return_qty=settle,cancelled_qty=cancel_units WHERE id=a.id;
  matched:=matched+settle;
  cancelled:=cancelled+cancel_units;
 END LOOP;
END $$;
UPDATE commerce.order_refund_allocations SET matched_return_qty=0,cancelled_qty=0 WHERE quantity=0;
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE commerce.order_refund_allocations
 ALTER COLUMN matched_return_qty SET NOT NULL,
 ALTER COLUMN cancelled_qty SET NOT NULL,
 ADD CONSTRAINT refund_unit_partition CHECK (
   matched_return_qty>=0 AND cancelled_qty>=0 AND matched_return_qty::bigint+cancelled_qty<=quantity);

-- One source for admission, labels, workspace filters and the next refund.
CREATE VIEW commerce.order_line_fulfillment AS
 SELECT l.order_id,l.id AS line_id,coalesce(l.quantity,0) AS quantity,coalesce(l.virtual,false) AS virtual,
        a.refunded_qty,a.cancelled_qty,a.matched_return_qty,a.shipped_refund_qty,s.shipped_qty,r.received_qty,
        CASE WHEN l.virtual THEN 0 ELSE greatest(0,l.quantity-greatest(s.shipped_qty,r.received_qty)-a.cancelled_qty) END AS pending_qty
 FROM commerce.order_lines l
 CROSS JOIN LATERAL (
    SELECT coalesce(sum(b.quantity),0)::int AS refunded_qty,
           coalesce(sum(b.cancelled_qty),0)::int AS cancelled_qty,
           coalesce(sum(b.matched_return_qty),0)::int AS matched_return_qty,
           coalesce(sum(b.quantity-b.matched_return_qty-b.cancelled_qty),0)::int AS shipped_refund_qty
    FROM commerce.order_refund_allocations b WHERE b.line_id=l.id
 ) a
 CROSS JOIN LATERAL (
    SELECT coalesce(sum(b.quantity),0)::int AS shipped_qty
    FROM commerce.order_fulfillment_lines b JOIN commerce.order_fulfillments f
     ON (f.order_id,f.id)=(b.order_id,b.fulfillment_id)
    WHERE b.order_id=l.order_id AND b.line_id=l.id AND f.status IS DISTINCT FROM 'reversed'
 ) s
 CROSS JOIN LATERAL (
    SELECT coalesce(sum(b.received_qty),0)::int AS received_qty
    FROM commerce.order_return_lines b WHERE b.order_id=l.order_id AND b.line_id=l.id
 ) r;

-- Never legitimize a shipment that already consumed a cancelled slot, or
-- reinterpret a recorded stock movement as a different physical event.
DO $$
BEGIN
 IF EXISTS (
  SELECT FROM (SELECT DISTINCT line_id FROM commerce.order_refund_allocations WHERE quantity>0) x
  JOIN commerce.order_line_fulfillment u ON u.line_id=x.line_id
  CROSS JOIN LATERAL (
   SELECT sum(p.refund_unshipped) AS unsent,sum(p.refund_shipped) AS sent
   FROM commerce.order_fulfillment_plans p WHERE p.order_id=u.order_id AND p.line_id=u.line_id
  ) credited
  WHERE u.cancelled_qty+greatest(u.shipped_qty,u.received_qty)>u.quantity
     OR u.shipped_refund_qty+u.received_qty>greatest(u.shipped_qty,u.received_qty)
     OR credited.unsent>u.cancelled_qty OR credited.sent>u.shipped_refund_qty
 ) THEN
  RAISE EXCEPTION 'Reconcile conflicting refund fulfillment and shipment history before upgrading';
 END IF;
END $$;

-- Both writers post under the order lock. Archive restore supplies the frozen
-- pair explicitly, since its inserts need not follow business event order.
CREATE FUNCTION commerce.classify_refund_units() RETURNS trigger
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
REVOKE ALL ON FUNCTION commerce.classify_refund_units() FROM PUBLIC;
CREATE TRIGGER classify_refund_units BEFORE INSERT OR UPDATE OF matched_return_qty,cancelled_qty
 ON commerce.order_refund_allocations FOR EACH ROW
 EXECUTE FUNCTION commerce.classify_refund_units();
