-- previous-release: b72db757d2620e46383b528d8684609bd30e670b
-- Use the same stock evidence at posting time and during upgrade. The
-- caller holds the order lock and preflight checks every order instead.
CREATE FUNCTION commerce.valid_restock_sources(target_order bigint)
RETURNS boolean LANGUAGE sql STABLE STRICT SET search_path=pg_catalog,pg_temp AS $$
WITH refund_scope AS NOT MATERIALIZED (SELECT target_order AS order_id)
-- A payment command identifies a money posting, not a stock decision.
-- Only posted credits or source-linked pending and written-off units can
-- consume the cancellation or shipment allowance of that exact refund.
, restock_requests AS (
 SELECT order_id,response->>'Command' AS command,
        count(*)=1 AND bool_and(status IN ('prepared','completed') AND response->'Restock'='true'::jsonb) AS requested,
        (array_agg(response->'Lines'))[1] AS items
 FROM commerce.order_operation_receipts JOIN refund_scope USING(order_id) WHERE action='order.refund.request'
 GROUP BY order_id,response->>'Command'
), reservations AS (
 SELECT order_id,command_id::text AS command,line_id::text AS item,
        owner_id::text AS owner,location_id::text AS location,quantity::numeric AS qty,false AS written_off
 FROM commerce.stock_restock_pending JOIN refund_scope USING(order_id)
 UNION ALL
 -- Keep malformed receipts in the review set instead of failing a cast
 -- or dropping the row when the evidence array is missing.
 SELECT r.order_id,r.response->>'command_id',l->>'line_id',l->>'owner_id',l->>'location_id',
        CASE WHEN r.status='saved' AND jsonb_typeof(l->'quantity')='number' THEN (l->>'quantity')::numeric END,true
 FROM commerce.order_operation_receipts r JOIN refund_scope USING(order_id) LEFT JOIN LATERAL jsonb_array_elements(
    CASE WHEN jsonb_typeof(r.response->'lines')='array' THEN r.response->'lines' END
 ) l ON true
 WHERE r.action='order.operation' AND r.response->>'action'='refund-restock'
   AND r.response->>'decision'='write_off'
), reservation_lines AS (
 SELECT s.*,r.id AS refund_id,a.line_id,
        count(*) OVER (PARTITION BY s.order_id,s.command,s.item,s.owner,s.location) AS copies
 FROM reservations s LEFT JOIN commerce.order_refunds r
   ON r.order_id=s.order_id AND r.ledger_refund_id::text=s.command AND r.restocked IS FALSE
 LEFT JOIN commerce.order_refund_allocations a
   ON a.order_id=s.order_id AND a.refund_id=r.id AND a.line_id::text=s.item AND a.quantity>0
), deferred_stock AS (
 SELECT order_id,refund_id,line_id,sum(qty) AS qty
 FROM reservation_lines GROUP BY order_id,refund_id,line_id
), source_lines AS (
 SELECT a.order_id,a.refund_id,a.line_id,a.cancelled_qty AS unsent,
        a.quantity-a.matched_return_qty-a.cancelled_qty AS sent,
        CASE WHEN r.restocked THEN a.quantity-a.matched_return_qty
             ELSE 0 END AS posted,d.qty AS reserved,
        -- Verify each stock claim before pooling quantities. Older requests
        -- can omit Lines; the payment and order lines are checked separately.
        r.ledger_refund_id IS NOT NULL AND (r.restocked OR d.qty IS NOT NULL) AND
          (i.requested IS NOT TRUE OR (i.items IS NOT NULL AND NOT i.items @>
            jsonb_build_array(jsonb_build_object('LineID',a.line_id,'Quantity',a.quantity)))) AS unauthorized
 FROM commerce.order_refund_allocations a JOIN refund_scope USING(order_id) JOIN commerce.order_refunds r
   ON (r.order_id,r.id)=(a.order_id,a.refund_id)
 LEFT JOIN restock_requests i ON i.order_id=r.order_id AND i.command=r.ledger_refund_id::text
 LEFT JOIN deferred_stock d ON (d.order_id,d.refund_id,d.line_id)=(a.order_id,a.refund_id,a.line_id)
 WHERE a.quantity>0
), warehouses AS (
 SELECT p.order_id,p.line_id,p.owner_id::text AS owner,p.location_id::text AS location,
        sum(p.refund_unshipped) AS unsent,sum(p.refund_shipped) AS sent
 FROM commerce.order_fulfillment_plans p JOIN refund_scope USING(order_id)
 WHERE p.refund_unshipped>0 OR p.refund_shipped>0
 GROUP BY p.order_id,p.line_id,p.owner_id,p.location_id
), warehouse_ledger AS (
 -- Posted movements identify a balance, not a refund line. Deduct each
 -- exactly once across every sale line sharing the same balance.
 SELECT order_id,owner,location,unsent+sent AS units FROM warehouses
 UNION ALL
 SELECT order_id,owner,location,-qty FROM reservation_lines
 UNION ALL
 SELECT o.order_id,m.owner_id::text,m.location_id::text,CASE WHEN m.delta>0 THEN -m.delta::bigint END
 FROM commerce.stock_movements m JOIN refund_scope o ON o.order_id::text=m.reference_id
 WHERE m.reference_kind='order' AND m.reason='order_refunded'
), source_budget AS (
 SELECT order_id,line_id,sum(least(posted,unsent)) AS unsent,sum(least(posted,sent)) AS sent
 FROM source_lines GROUP BY order_id,line_id
), line_credits AS (
 SELECT order_id,line_id,sum(unsent) AS unsent,sum(sent) AS sent
 FROM warehouses GROUP BY order_id,line_id
), claim_limits AS (
 -- Each command/location pair can use only a type present on BOTH
 -- the original allocation and its own warehouse plan.
 SELECT s.order_id,s.refund_id,s.line_id,s.owner,s.location,s.qty,
        a.unsent AS cancelled,a.sent AS shipped,w.unsent,w.sent,
        least(s.qty,a.unsent,w.unsent) AS max_unsent,least(s.qty,a.sent,w.sent) AS max_sent
 FROM reservation_lines s JOIN source_lines a USING(order_id,refund_id,line_id)
 JOIN warehouses w USING(order_id,line_id,owner,location)
), claims AS (
 -- Bound each claim by what the other claims could cover at most.
 -- Ambiguous splits need review, never a guess at a physical source.
 SELECT c.*,
        greatest(0,qty-max_sent,
          sum(qty-max_unsent) OVER cmd-shipped+max_unsent,
          sum(qty-max_unsent) OVER loc-c.sent+max_unsent,
          l.unsent-b.unsent-sum(max_unsent) OVER item+max_unsent) AS take_unsent,
        greatest(0,qty-max_unsent,
          sum(qty-max_sent) OVER cmd-cancelled+max_sent,
          sum(qty-max_sent) OVER loc-c.unsent+max_sent,
          l.sent-b.sent-sum(max_sent) OVER item+max_sent) AS take_sent
 FROM claim_limits c JOIN source_budget b USING(order_id,line_id)
 JOIN line_credits l USING(order_id,line_id)
 WINDOW cmd AS (PARTITION BY order_id,line_id,refund_id),
        loc AS (PARTITION BY order_id,line_id,owner,location),
        item AS (PARTITION BY order_id,line_id)
), source_invalid AS (
 SELECT order_id FROM warehouse_ledger GROUP BY order_id,owner,location
 HAVING sum(units)<>0 OR count(units)<>count(*)
 UNION
 SELECT s.order_id FROM reservation_lines s
 WHERE s.line_id IS NULL OR s.qty IS NULL OR s.qty<=0 OR trunc(s.qty)<>s.qty OR s.copies<>1
   OR NOT EXISTS (SELECT FROM warehouses w WHERE w.order_id=s.order_id AND w.line_id=s.line_id
     AND w.owner=s.owner AND w.location=s.location)
 UNION
 SELECT order_id FROM claims GROUP BY order_id,line_id,refund_id
 HAVING bool_or(take_unsent+take_sent<>qty) OR sum(take_unsent)>max(cancelled) OR sum(take_sent)>max(shipped)
 UNION
 SELECT order_id FROM claims GROUP BY order_id,line_id,owner,location
 HAVING sum(take_unsent)>max(unsent) OR sum(take_sent)>max(sent)
 UNION
 SELECT order_id FROM reservation_lines GROUP BY order_id,command
 HAVING bool_or(written_off)<>bool_and(written_off)
 UNION
 -- A price or shipping adjustment has no physical line to credit.
 SELECT r.order_id FROM commerce.order_refunds r JOIN refund_scope USING(order_id)
 WHERE r.ledger_refund_id IS NOT NULL AND r.restocked AND NOT EXISTS (
   SELECT FROM commerce.order_refund_allocations a
   WHERE (a.order_id,a.refund_id)=(r.order_id,r.id) AND a.quantity>0
 )
 UNION
 SELECT order_id FROM source_lines WHERE unauthorized OR reserved>unsent+sent
 UNION
 -- A movement can only consume credit from a refunded line.
 SELECT l.order_id FROM line_credits l LEFT JOIN source_budget b USING(order_id,line_id)
 LEFT JOIN (
   SELECT order_id,line_id,sum(take_unsent) AS unsent,sum(take_sent) AS sent
   FROM claims GROUP BY order_id,line_id
 ) d USING(order_id,line_id)
 WHERE l.unsent>coalesce(b.unsent,0)+coalesce(d.unsent,0)
    OR l.sent>coalesce(b.sent,0)+coalesce(d.sent,0)
 UNION
 SELECT x.order_id FROM source_budget x JOIN commerce.order_line_fulfillment u USING(order_id,line_id)
 CROSS JOIN LATERAL (
   SELECT coalesce(sum(b.authorized_qty-b.received_qty),0) AS outstanding
   FROM commerce.order_return_lines b JOIN commerce.order_returns r ON (r.order_id,r.id)=(b.order_id,b.return_id)
   WHERE b.order_id=x.order_id AND b.line_id=x.line_id AND r.status IN ('authorized','partial')
 ) a
 WHERE u.cancelled_qty+greatest(u.shipped_qty,u.received_qty)>u.quantity
    OR u.matched_return_qty>u.received_qty
    OR u.shipped_refund_qty+u.received_qty+a.outstanding>greatest(u.shipped_qty,u.received_qty)
)
SELECT NOT EXISTS (SELECT FROM source_invalid)
$$;
REVOKE ALL ON FUNCTION commerce.valid_restock_sources(bigint) FROM PUBLIC;

-- Take the native order lock before an item claim becomes visible. Payment
-- has no UPDATE privilege on orders. The trigger only locks the order linked
-- to this receipt and never holds it across a provider request.
CREATE FUNCTION commerce.lock_refund_fulfillment() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 PERFORM o.id FROM commerce.payment_captures c
 JOIN commerce.orders o ON o.id=c.woo_order_id
 WHERE c.id=NEW.receipt_id FOR NO KEY UPDATE OF o;
 RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.lock_refund_fulfillment() FROM PUBLIC;

-- Online claims start pending, external refunds start confirmed. Confirmation
-- keeps the pending reservation. A failed claim releases it automatically.
CREATE TRIGGER lock_refund_fulfillment BEFORE INSERT ON commerce.payment_refunds
FOR EACH ROW WHEN (NEW.state IN ('pending','confirmed')
 AND jsonb_path_exists(NEW.lines,'$.* ? (@.quantity > 0)'))
EXECUTE FUNCTION commerce.lock_refund_fulfillment();

-- Leave posted fulfillment facts unchanged for the projection writer.
-- The claim first matches received returns, then cancels unshipped units,
-- and only its remainder competes with authorizations for shipped units.
CREATE VIEW commerce.order_line_shipping WITH (security_invoker=true) AS
 SELECT u.order_id,u.line_id,u.quantity,u.virtual,u.refunded_qty,u.shipped_qty,u.shipped_refund_qty,
        greatest(0,u.pending_qty-claim.units)::int AS pending_qty,
        greatest(0,claim.units-u.pending_qty)::int AS pending_refund_qty
 FROM commerce.order_line_fulfillment u
 CROSS JOIN LATERAL (
   SELECT greatest(0,coalesce(sum((r.lines->(u.line_id::text)->>'quantity')::int),0)
                  -u.received_qty+u.matched_return_qty) AS units
   FROM commerce.orders o JOIN commerce.payment_capture_history c
     ON c.woo_order_id=o.id AND c.checkout_id=o.checkout_id::text
     AND c.payment_reference=o.provider_reference AND c.currency=o.currency
     AND c.currency_scale=o.price_decimals
   JOIN commerce.payment_refund_history r ON r.receipt_id=c.id
   WHERE o.id=u.order_id AND r.state IN ('pending','confirmed')
     AND NOT EXISTS (
        SELECT FROM commerce.order_refunds posted WHERE posted.order_id=o.id
          AND encode(sha256(uuid_send((SELECT store_id FROM public.store_identity)) ||
                            uuid_send(posted.ledger_refund_id)),'hex')=r.id)
 ) claim;

CREATE INDEX refund_stock_by_order ON commerce.stock_movements(reference_id)
 WHERE reference_kind='order' AND reason='order_refunded';
