-- name: NextPaymentFact :one
SELECT i.store_id, o.event_id, o.digest, o.state, coalesce(o.job_id,0)::bigint AS job_id
FROM commerce.payment_outbox o CROSS JOIN public.store_identity i
WHERE o.event_id = (SELECT h.event_id FROM commerce.payment_outbox h
  WHERE h.state IN ('queued','working') OR (h.state='ready' AND h.due_at<=now())
  ORDER BY (h.state IN ('queued','working')) DESC,h.due_at,h.created_at,h.event_id LIMIT 1)
AND o.due_at<=now() LIMIT 1 FOR NO KEY UPDATE OF o SKIP LOCKED;
-- name: EnqueuePaymentFact :execrows
UPDATE commerce.payment_outbox SET state='queued',job_id=sqlc.arg(job)::bigint,last_turn=now(),due_at=now()+make_interval(secs=>sqlc.arg(seconds)::int)
WHERE event_id = @event_id AND digest = @digest;

-- name: StartPaymentFact :one
UPDATE commerce.payment_outbox SET state='working',due_at=now()+make_interval(secs=>sqlc.arg(seconds)::int),
 wake_hash=CASE WHEN topic='payment.recheck' AND NOT recheck_resolved THEN sqlc.arg(wake_hash)::bytea END
WHERE (SELECT store_id FROM public.store_identity) = @expected_identity::uuid AND event_id = @event_id AND digest = @digest AND job_id=sqlc.arg(job)::bigint AND state='queued' RETURNING body,topic,recheck_resolved;

-- name: FinishPaymentFact :one
-- An unresolved recheck takes its next turn after a minute, then after twice as
-- long each time up to fifteen minutes, and never before the wait payments relayed.
UPDATE commerce.payment_outbox AS fact SET wake_hash=NULL,
 state=CASE WHEN sqlc.arg(state)::text IN ('done','ready') AND topic='payment.recheck' AND NOT recheck_resolved
     AND EXISTS (SELECT FROM commerce.refund_review rv WHERE rv.event_id=fact.event_id
                 AND (rv.version_conflict OR (fact.recheck_attempts>=999 AND sqlc.arg(seconds)::int=0)))
     THEN 'quarantined'
   WHEN sqlc.arg(state)::text='done' AND topic='payment.recheck' AND NOT recheck_resolved THEN 'ready' ELSE sqlc.arg(state) END,
 recheck_attempts=CASE WHEN sqlc.arg(state) IN ('done','ready') AND topic='payment.recheck' AND NOT recheck_resolved THEN least(recheck_attempts+1,1000) ELSE recheck_attempts END,
 due_at=now()+make_interval(secs=>CASE WHEN sqlc.arg(state) IN ('done','ready') AND topic='payment.recheck' AND NOT recheck_resolved
   THEN greatest(sqlc.arg(seconds)::int,least(900,60*(1<<least(recheck_attempts,4)::int))) ELSE sqlc.arg(seconds)::int END)
WHERE fact.event_id = @event_id AND digest = @digest AND job_id=sqlc.arg(job)::bigint AND state='working' AND due_at>now() RETURNING state;

-- name: PaymentFactReceipt :one
SELECT digest FROM commerce.payment_outbox_receipts WHERE event_id = @event_id AND consumer='payment_outbox';

-- name: RecordPaymentFact :exec
INSERT INTO commerce.payment_outbox_receipts(event_id,digest,consumer) VALUES(@event_id,@digest,'payment_outbox');

-- name: RedrivePaymentFact :execrows
UPDATE commerce.payment_outbox SET state='ready',recheck_attempts=0,due_at=now() WHERE (SELECT store_id FROM public.store_identity) = @expected_identity::uuid AND event_id = @event_id AND digest = @digest AND state='quarantined';

-- name: ApplyNativeRefund :one
WITH work AS MATERIALIZED (
 SELECT p.*,h.kind,c.original_lines,o.id AS native_order,o.version AS order_version,o.price_decimals,
   coalesce(o.refunded_total,0) AS refunded,o.total_amount,h.receipt_id,
   o.business_purchase ? 'deposit_amount' AS instalment, o.paid_at IS NULL AND o.business_purchase ? 'deposit_amount' AS deposit_only,
   CASE WHEN o.business_purchase->>'deposit_reference'=p.payment_reference THEN (o.business_purchase->>'deposit_amount')::numeric
        WHEN o.business_purchase ? 'deposit_amount' AND o.paid_at IS NOT NULL THEN (o.business_purchase->>'balance_amount')::numeric
        ELSE o.total_amount END AS receipt_amount,
   coalesce((intent.response->>'Restock')::boolean,false) AS restock,intent.response->>'Reason' AS reason
 FROM commerce.payment_refund_work p
 JOIN commerce.jobs_payment_refund_history h ON h.command_id=p.command_id
 JOIN commerce.payment_capture_history c ON c.id=h.receipt_id
 JOIN commerce.orders o ON o.checkout_id::text=p.checkout_id
   AND (o.provider_reference=p.payment_reference OR o.business_purchase->>'deposit_reference'=p.payment_reference) AND o.currency=p.currency
 LEFT JOIN commerce.order_operation_receipts intent ON intent.order_id=o.id
   AND intent.action='order.refund.request' AND intent.response->>'Command'=p.command_id::text
 WHERE p.event_id = @event_id AND p.digest = @digest AND p.wake_hash = @wake_hash::bytea
 AND h.state='confirmed' AND h.expected_version=p.expected_version
 AND p.woo_order_id=o.id AND p.currency_scale=o.price_decimals
), prior_postings AS MATERIALIZED (
 SELECT r.* FROM work w JOIN commerce.order_refunds r ON r.order_id=w.native_order
 WHERE NOT w.instalment OR EXISTS (SELECT FROM commerce.jobs_payment_refund_history h
    WHERE h.receipt_id=w.receipt_id AND h.command_id=r.ledger_refund_id)
), allocations AS MATERIALIZED (
 -- Decode the immutable capture evidence once, before touching the order.
 SELECT CASE WHEN e.key ~ '^[1-9][0-9]*$' THEN e.key::bigint END AS line_id,
        CASE WHEN e.key ~ '^shipping:[1-9][0-9]*$' THEN split_part(e.key,':',2)::bigint END AS shipping_id,
        (e.value->>'quantity')::integer AS quantity,
        (e.value->>'net')::numeric/power(10::numeric,w.price_decimals) AS net,
        coalesce(t.tax,0) AS tax,coalesce(t.rates,'{}') AS taxes_by_rate,
        w.original_lines->e.key AS charged,
        (w.original_lines->e.key->>'net')::numeric/power(10::numeric,w.price_decimals) AS charged_net,
        CASE WHEN w.original_lines IS NOT NULL THEN coalesce((SELECT sum(v.value::numeric)
          FROM jsonb_each_text(nullif(w.original_lines->e.key->'taxes','null'::jsonb)) v),0)
          /power(10::numeric,w.price_decimals) END AS charged_tax
 FROM work w CROSS JOIN LATERAL jsonb_each(w.lines) e
 CROSS JOIN LATERAL (
    SELECT sum(v.value::numeric/power(10::numeric,w.price_decimals)) AS tax,
           jsonb_object_agg(v.key,v.value::numeric/power(10::numeric,w.price_decimals)) AS rates
    FROM jsonb_each_text(nullif(e.value->'taxes','null'::jsonb)) v
 ) t
), changed AS (
 UPDATE commerce.orders o SET refunded_total=w.refunded+w.amount_minor/power(10::numeric,w.price_decimals),
 funds_state=CASE WHEN w.deposit_only THEN CASE WHEN w.amount_minor=w.remaining THEN 'refunded' ELSE 'unpaid' END
                  WHEN w.refunded*power(10::numeric,w.price_decimals)+w.amount_minor=w.total_amount*power(10::numeric,w.price_decimals)
                  THEN 'refunded' ELSE 'partially_refunded' END,
 version=o.version+1,updated_at=now()
 FROM work w WHERE o.id=w.native_order AND o.version=w.expected_version
 AND w.price_decimals BETWEEN 0 AND 6 AND w.amount_minor<=w.remaining
 AND (SELECT sum(a.net+a.tax) FROM allocations a)*power(10::numeric,w.price_decimals)=w.amount_minor
 AND NOT EXISTS(SELECT FROM allocations a
     LEFT JOIN commerce.order_line_sales l ON l.id=a.line_id AND l.order_id=w.native_order
     LEFT JOIN commerce.order_shipping_sales s ON s.id=a.shipping_id AND s.order_id=w.native_order
     LEFT JOIN LATERAL (
        SELECT sum(v.quantity) AS qty, sum(v.net) AS net, sum(v.tax) AS tax
        FROM commerce.order_refund_allocations v JOIN prior_postings r ON r.id=v.refund_id AND r.order_id=v.order_id
        WHERE v.line_id=a.line_id OR v.shipping_id=a.shipping_id
     ) used ON true
     WHERE (l.id IS NULL AND s.id IS NULL)
        OR l.refunded_qty+a.quantity>coalesce(l.quantity,0)
        OR (a.quantity>0 AND NOT EXISTS (
           SELECT FROM commerce.refund_unit_split(w.native_order,a.line_id,a.quantity)))
        -- The receipt apportions minor units across the entire checkout.
        -- A sum of rounded rates may differ from the rounded raw line tax.
        OR (w.original_lines IS NOT NULL AND (a.charged_net IS NULL
           OR coalesce(used.qty,0)+a.quantity>coalesce((a.charged->>'quantity')::bigint,0)))
        -- A receipt fixes each rate separately. A balanced total cannot
        -- borrow cents from another rate or another line.
        OR EXISTS (
           SELECT FROM jsonb_each_text(a.taxes_by_rate) rate
           WHERE rate.key !~ '^[1-9][0-9]*$' OR rate.value IS NULL OR rate.value::numeric<0
              OR (w.original_lines IS NOT NULL AND (
                  a.charged->'taxes'->>rate.key IS NULL OR
                  (rate.value::numeric+coalesce((
                      SELECT sum((prev.taxes_by_rate->>rate.key)::numeric)
                      FROM commerce.order_refund_allocations prev JOIN prior_postings r ON r.id=prev.refund_id AND r.order_id=prev.order_id
                      WHERE prev.order_id=w.native_order
                        AND (prev.line_id=a.line_id OR prev.shipping_id=a.shipping_id)
                  ),0))*power(10::numeric,w.price_decimals)>(a.charged->'taxes'->>rate.key)::numeric))
        )
        OR round(coalesce(used.net,0),w.price_decimals)+a.net>
           coalesce(a.charged_net,round(coalesce(l.total_net,s.amount,0),w.price_decimals))
        OR round(coalesce(used.tax,0),w.price_decimals)+a.tax>
           coalesce(a.charged_tax,round(coalesce(l.total_tax,s.tax,0),w.price_decimals)))
 AND CASE WHEN w.instalment THEN w.refunded=coalesce((SELECT sum(r.amount) FROM commerce.order_refunds r WHERE r.order_id=w.native_order),0)
 AND coalesce((SELECT sum(r.amount) FROM prior_postings r),0)*power(10::numeric,w.price_decimals)=w.captured_minor-w.remaining
 ELSE w.refunded*power(10::numeric,w.price_decimals)=w.captured_minor-w.remaining END
 AND w.receipt_amount*power(10::numeric,w.price_decimals)=w.captured_minor
 AND w.refunded*power(10::numeric,w.price_decimals)+w.amount_minor<=w.total_amount*power(10::numeric,w.price_decimals)
 AND NOT EXISTS(SELECT FROM commerce.order_operation_receipts r WHERE r.intent_key=w.command_id)
 RETURNING o.id,o.version
), returned AS MATERIALIZED (
 -- Reserve each warehouse once, including a deferred stock adjustment.
 SELECT a.line_id,r.owner_id::bigint AS owner_id,r.location_id::bigint AS location_id,r.units::integer AS units
 FROM changed c CROSS JOIN work w CROSS JOIN allocations a
 CROSS JOIN LATERAL commerce.reserve_refund_stock(c.id,a.line_id,a.quantity) r
 WHERE w.restock AND a.quantity>0
), stock_policy AS MATERIALIZED (
 -- Serialize any stock adjustment with changes to the merchant's lock.
 SELECT inventory_locked FROM commerce.store_settings FOR SHARE
), locked_balances AS MATERIALIZED (
 -- Read each affected owner's balances under the same ordered locks used to
 -- compute its movement total, including locations with no returned units.
 SELECT b.owner_id,b.location_id,b.quantity
 FROM commerce.stock_balances b
 WHERE b.owner_id IN (SELECT r.owner_id FROM returned r WHERE r.units>0)
   AND NOT EXISTS(SELECT FROM stock_policy WHERE inventory_locked)
 ORDER BY b.owner_id,b.location_id FOR NO KEY UPDATE OF b
), blocked AS MATERIALIZED (
 SELECT EXISTS(SELECT FROM stock_policy WHERE inventory_locked) OR EXISTS(SELECT FROM returned r WHERE r.units>0 AND NOT EXISTS(
     SELECT FROM locked_balances b WHERE b.owner_id=r.owner_id AND b.location_id=r.location_id)) AS missing
), pending AS (
 INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity)
 SELECT c.id,w.command_id,r.line_id,r.owner_id,r.location_id,sum(r.units)::int
 FROM returned r CROSS JOIN changed c CROSS JOIN work w CROSS JOIN blocked x
 WHERE x.missing AND r.units>0 GROUP BY c.id,w.command_id,r.line_id,r.owner_id,r.location_id
), balances AS (
 UPDATE commerce.stock_balances b SET quantity=b.quantity+r.units
 FROM (SELECT owner_id,location_id,sum(units) AS units FROM returned WHERE units>0 GROUP BY owner_id,location_id) r
 JOIN locked_balances held ON held.owner_id=r.owner_id AND held.location_id=r.location_id
 WHERE b.owner_id=r.owner_id AND b.location_id=r.location_id AND NOT (SELECT missing FROM blocked)
 RETURNING b.owner_id,b.location_id,b.quantity,r.units
), released AS (
 UPDATE commerce.order_lines l SET deducted_qty=l.deducted_qty-r.units
 FROM (SELECT r.line_id,sum(r.units) AS units FROM returned r JOIN balances b USING(owner_id,location_id) GROUP BY r.line_id) r,changed c
 WHERE l.order_id=c.id AND l.id=r.line_id
), moved AS (
 INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id)
 SELECT b.owner_id,b.location_id,b.quantity-b.units,b.quantity,
   (SELECT sum(t.quantity) FROM locked_balances t WHERE t.owner_id=b.owner_id)
   +(SELECT sum(x.units) FROM balances x WHERE x.owner_id=b.owner_id),
   b.units,'order_refunded','order',c.id::text FROM balances b CROSS JOIN changed c
), refund AS (
 INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,kind,provider_reference,amount,tax_amount,refund_shipping,reason,restocked)
 SELECT c.id,w.command_id,w.kind,w.refund_reference,w.amount_minor/power(10::numeric,w.price_decimals),
        (SELECT sum(a.tax) FROM allocations a),EXISTS(SELECT FROM allocations a WHERE a.shipping_id IS NOT NULL),
        -- Always materialize reservations before inserting allocations,
        -- even when locked inventory short-circuits the balance update.
        w.reason,coalesce((SELECT bool_and(b.owner_id IS NOT NULL)
                           FROM returned r LEFT JOIN balances b USING(owner_id,location_id)),false)
 FROM work w CROSS JOIN changed c RETURNING order_id,id
), posted AS (
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,shipping_id,quantity,net,tax,taxes_by_rate)
 SELECT f.order_id,f.id,a.line_id,a.shipping_id,a.quantity,a.net,a.tax,a.taxes_by_rate
 FROM refund f CROSS JOIN allocations a
), timeline AS (
 INSERT INTO commerce.order_notes(order_id,event_key,author_kind,customer_visible,body,kind)
 SELECT c.id,w.command_id::text,'system',false,'Refund recorded','refund_settled'
 FROM work w CROSS JOIN changed c
), receipt AS (
 INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 SELECT c.id,w.command_id,'payment.refund','completed',
 jsonb_build_object('command_id',w.command_id,'order_id',c.id,'refund_id',f.id,'version',c.version,'observed_version',c.version,
 'prior_refunds_sha256',(SELECT encode(sha256(convert_to(coalesce(string_agg(r.id::text,',' ORDER BY r.id),''),'UTF8')),'hex')
 FROM prior_postings r WHERE r.order_id=c.id AND r.ledger_refund_id IS NOT NULL))
 FROM work w CROSS JOIN changed c JOIN refund f ON f.order_id=c.id
 RETURNING response
)
SELECT response, ARRAY(SELECT DISTINCT owner_id FROM balances)::bigint[] AS owners FROM receipt UNION ALL
SELECT r.response || jsonb_build_object('observed_version',w.order_version), '{}'::bigint[] FROM work w
JOIN commerce.order_operation_receipts r ON r.intent_key=w.command_id AND r.order_id=w.native_order
WHERE r.action='payment.refund' AND r.status='completed';

-- name: OriginalHoldProjection :one
SELECT p.event_id, o.id AS order_id, p.hold_version::bigint AS version, p.hold_required::boolean AS required
FROM commerce.payment_hold_work p JOIN commerce.orders o ON (o.id=p.woo_order_id OR p.woo_order_id IS NULL AND NOT (o.business_purchase ? 'deposit_amount')) AND o.checkout_id::text=p.checkout_id
 AND (o.provider_reference=p.payment_reference OR o.business_purchase->>'deposit_reference'=p.payment_reference)
WHERE p.event_id = @event_id AND p.digest = @digest AND p.wake_hash = @wake_hash::bytea;

-- name: ApplyNativeHold :one
WITH work AS MATERIALIZED (
 SELECT p.*,o.id,o.version FROM commerce.payment_hold_work p JOIN commerce.orders o ON (o.id=p.woo_order_id OR p.woo_order_id IS NULL AND NOT (o.business_purchase ? 'deposit_amount')) AND o.checkout_id::text=p.checkout_id
 AND (o.provider_reference=p.payment_reference OR o.business_purchase->>'deposit_reference'=p.payment_reference)
 WHERE p.event_id = @event_id AND p.digest = @digest AND p.wake_hash = @wake_hash::bytea
), changed AS (
 UPDATE commerce.orders o SET fulfillment_holds=ARRAY(SELECT DISTINCT reason FROM unnest(
 array_remove(coalesce(o.fulfillment_holds,'{}'::text[]),'dispute') ||
 CASE WHEN w.hold_required OR @retain::boolean THEN ARRAY['dispute'] ELSE '{}'::text[] END) reason ORDER BY reason),
 version=o.version+1,updated_at=now()
 FROM work w WHERE o.id=w.id AND o.version=w.hold_version
 AND NOT EXISTS(SELECT FROM commerce.order_operation_receipts r WHERE r.intent_key=w.event_id)
 RETURNING o.id,o.version,o.fulfillment_holds
), timeline AS (
 INSERT INTO commerce.order_notes(order_id,event_key,author_kind,customer_visible,body,kind)
 SELECT c.id,w.event_id::text,'system',false,'Dispute hold reviewed','dispute_reviewed' FROM changed c CROSS JOIN work w
), receipt AS (
 INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 SELECT c.id,w.event_id,'payment.hold','completed',jsonb_build_object('command_id',w.event_id,'order_id',c.id,
 'version',c.version,'observed_version',c.version,'hold_reasons',c.fulfillment_holds,'dispute_retained',@retain::boolean)
 FROM changed c CROSS JOIN work w RETURNING response
)
SELECT response FROM receipt UNION ALL
SELECT r.response || jsonb_build_object('observed_version',w.version) FROM work w JOIN commerce.order_operation_receipts r
 ON r.order_id=w.id AND r.intent_key=w.event_id WHERE r.action='payment.hold' AND r.status='completed';

-- name: ClaimNativeCheckout :one
-- Consumes the one-use permit payments wrote for this exact request body under
-- its live command lease. Nothing below runs without it.
UPDATE commerce.checkout_commands c SET native_claimed=true
WHERE (SELECT store_id FROM public.store_identity) = @expected_identity::uuid AND NOT c.native_claimed AND c.command_id = @command_id
 AND c.native_permit_hash = @permit::bytea AND c.state='claimed' AND c.lease_until>clock_timestamp()
 AND c.operation = @operation AND c.checkout_id = @checkout_id AND c.quote_revision = @revision AND c.attempt_id = @attempt
RETURNING c.command_id;

-- name: NativeCheckoutReceipt :one
-- A command that already ran answers with what it did then, whatever happened to the order since.
SELECT r.response FROM commerce.order_operation_receipts r
WHERE r.intent_key = @command_id AND r.action = @action::text AND r.status='completed';

-- name: LockNativeCheckoutOrder :one
SELECT o.id, o.version, coalesce(nullif(o.number,''),o.id::text)::text AS number, coalesce(o.order_state,'')::text AS order_state,
       (o.business_purchase ? 'deposit_amount')::boolean AS has_deposit, o.business_purchase,
       CASE WHEN o.business_purchase ? 'deposit_amount' THEN coalesce(commerce.company_card_part(o.id),'') ELSE '' END::text AS payment_part,
       coalesce(o.funds_state,'')::text AS funds_state, coalesce(o.stock_state,'')::text AS stock_state,
       coalesce(o.currency,'')::text AS currency, coalesce(o.total_amount,0)::text AS total_amount,
       coalesce(o.provider_reference,'')::text AS provider_reference, coalesce(o.fulfillment_holds,'{}')::text[] AS fulfillment_holds,
       clock_timestamp()::timestamptz AS at
FROM commerce.orders o WHERE o.checkout_id = @checkout_id::uuid
ORDER BY o.id DESC LIMIT 1 FOR UPDATE OF o;

-- name: NativeCheckoutLines :one
-- Order lines and shipping lines in the order the Storefront wrote them, which is the frozen quote's order.
SELECT coalesce((SELECT array_agg(l.id ORDER BY l.id) FROM commerce.order_lines l WHERE l.order_id = @order_id),'{}')::bigint[] AS items,
       coalesce((SELECT array_agg(l.id ORDER BY l.id) FROM commerce.order_shipping_lines l WHERE l.order_id = @order_id),'{}')::bigint[] AS shipping,
       coalesce((SELECT jsonb_agg(jsonb_build_object('owner_id',h.owner_id,'location_id',h.location_id,'quantity',h.quantity,'expires_at',h.expires_at) ORDER BY h.owner_id,h.location_id)
          FROM commerce.stock_holds h WHERE h.order_id = @order_id),'[]'::jsonb)::jsonb AS reservations;

-- name: LockNativeCheckoutStock :many
-- Taken before the hold or the deduction reads other checkouts' holds: the
-- next statement's snapshot then includes every reservation that got here first.
SELECT b.owner_id, b.location_id, b.quantity FROM commerce.stock_balances b
-- Unassigned debt or a hold may consume capacity across locations.
WHERE b.owner_id IN (SELECT p.owner_id FROM commerce.order_fulfillment_plans p
     WHERE p.order_id = @order_id AND p.owner_id IS NOT NULL AND NOT coalesce(p.backorder,false) AND p.quantity>0)
ORDER BY b.owner_id, b.location_id FOR NO KEY UPDATE OF b;

-- name: HoldNativeCheckoutStock :one
-- Replaces this order's holds, or leaves it with none when any planned unit is
-- not covered by the balance less what other live checkouts hold.
WITH plan AS (
  SELECT p.owner_id, coalesce(p.location_id,0)::bigint AS location_id, sum(p.quantity)::bigint AS quantity
  FROM commerce.order_fulfillment_plans p
  WHERE p.order_id = @order_id AND p.owner_id IS NOT NULL AND NOT coalesce(p.backorder,false) AND p.quantity>0
  GROUP BY p.owner_id, coalesce(p.location_id,0)
), held AS (
  SELECT h.owner_id, coalesce(h.location_id,0)::bigint AS location_id, sum(h.quantity)::bigint AS quantity
  FROM commerce.stock_holds h
  WHERE (h.expires_at IS NULL OR h.expires_at>clock_timestamp()) AND h.order_id IS DISTINCT FROM @order_id::bigint
  GROUP BY h.owner_id, coalesce(h.location_id,0)
), covered AS (
  SELECT NOT EXISTS (SELECT FROM plan p
    LEFT JOIN commerce.stock_balances b ON b.owner_id=p.owner_id AND b.location_id=p.location_id
    LEFT JOIN held h ON h.owner_id=p.owner_id AND h.location_id=p.location_id
    LEFT JOIN commerce.stock_locations l ON l.location_id=p.location_id
    WHERE p.location_id=0 OR NOT (l.active AND l.fulfills_online)
       OR coalesce(b.quantity,0)-coalesce(h.quantity,0) < p.quantity)
    AND NOT EXISTS (SELECT FROM plan p GROUP BY p.owner_id
        HAVING sum(p.quantity)>commerce.online_stock(p.owner_id,@order_id::bigint)) AS ok
), dropped AS (
  DELETE FROM commerce.stock_holds h WHERE h.order_id = @order_id
), kept AS (
  INSERT INTO commerce.stock_holds(order_id,checkout_id,owner_id,location_id,quantity,expires_at)
  SELECT @order_id,@checkout_id::uuid,p.owner_id,NULLIF(p.location_id,0),p.quantity,@expires_at::timestamptz
  FROM plan p CROSS JOIN covered c WHERE c.ok
  RETURNING 1
)
SELECT c.ok::boolean AS covered, (SELECT count(*) FROM kept)::bigint AS holds FROM covered c;

-- name: DeductNativeCheckoutStock :one
-- The paid order's units leave the balances its holds reserved. A balance that
-- no longer covers its line changes nothing here and the caller records a shortfall.
WITH physical AS MATERIALIZED (
  SELECT p.line_id,p.owner_id,coalesce(p.location_id,0)::bigint AS location_id,p.quantity
  FROM commerce.order_fulfillment_plans p
  WHERE p.order_id = @order_id AND p.owner_id IS NOT NULL AND NOT coalesce(p.backorder,false) AND p.quantity>0
), plan AS (
  SELECT owner_id,location_id,sum(quantity)::bigint AS quantity
  FROM physical GROUP BY owner_id,location_id
), short AS (
  SELECT EXISTS (SELECT FROM plan p
    LEFT JOIN commerce.stock_balances b ON b.owner_id=p.owner_id AND b.location_id=p.location_id
    LEFT JOIN commerce.stock_locations l ON l.location_id=p.location_id
    WHERE p.location_id=0 OR NOT (l.active AND l.fulfills_online)
       OR coalesce(b.quantity,0) - coalesce((SELECT sum(h.quantity) FROM commerce.stock_holds h
      WHERE h.order_id IS DISTINCT FROM @order_id::bigint AND (h.expires_at IS NULL OR h.expires_at>clock_timestamp())
        AND h.owner_id=p.owner_id AND coalesce(h.location_id,0)=p.location_id),0) < p.quantity)
    OR EXISTS (SELECT FROM plan p GROUP BY p.owner_id
        HAVING sum(p.quantity)>commerce.online_stock(p.owner_id,@order_id::bigint)) AS missing
), changed AS (
  UPDATE commerce.stock_balances b SET quantity=b.quantity-p.quantity
  FROM plan p CROSS JOIN short s
  WHERE NOT s.missing AND b.owner_id=p.owner_id AND b.location_id=p.location_id
  RETURNING b.owner_id,b.location_id,(b.quantity+p.quantity)::bigint AS before_balance,b.quantity AS after_balance,p.quantity AS taken
), moved AS (
  INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id)
  SELECT c.owner_id,c.location_id,c.before_balance,c.after_balance,
    (SELECT sum(t.quantity) FROM commerce.stock_balances t WHERE t.owner_id=c.owner_id)
      - (SELECT sum(x.taken) FROM changed x WHERE x.owner_id=c.owner_id),
    -c.taken,'order_paid','order',sqlc.arg(order_id)::bigint::text
  FROM changed c
), released AS (
  DELETE FROM commerce.stock_holds h USING short s WHERE NOT s.missing AND h.order_id = @order_id
), lines AS (
  -- Fully backordered lines have no movement and zero units eligible for restock.
  UPDATE commerce.order_lines l SET deducted_qty=coalesce((
    SELECT sum(p.quantity)::integer FROM physical p JOIN changed c
      ON c.owner_id=p.owner_id AND c.location_id=p.location_id
    WHERE p.line_id=l.id AND p.owner_id=l.owner_id
  ),0) FROM short s
  WHERE NOT s.missing AND l.order_id = @order_id AND l.owner_id IS NOT NULL
)
SELECT (NOT s.missing)::boolean AS deducted, ARRAY(SELECT DISTINCT owner_id FROM changed)::bigint[] AS owners FROM short s;

-- name: ReleaseNativeCheckoutHolds :execrows
DELETE FROM commerce.stock_holds h WHERE h.order_id = @order_id::bigint;

-- name: AdvanceNativeCheckoutOrder :one
-- One version step per executed command. Empty text arguments keep the stored value.
UPDATE commerce.orders o SET
  order_state=coalesce(NULLIF(@order_state::text,''),o.order_state),
  funds_state=coalesce(NULLIF(@funds_state::text,''),o.funds_state),
  stock_state=coalesce(NULLIF(@stock_state::text,''),o.stock_state),
  business_purchase=CASE WHEN @deposit::boolean THEN o.business_purchase ||
    jsonb_build_object('deposit_received',true,'deposit_reference',@provider_reference::text)
    ELSE o.business_purchase END,
  provider_reference=coalesce(NULLIF(@provider_reference::text,''),o.provider_reference),
  fulfillment_holds=CASE WHEN @shortfall::boolean THEN ARRAY(SELECT DISTINCT r FROM unnest(coalesce(o.fulfillment_holds,'{}'::text[])||ARRAY['stock_shortfall']) r ORDER BY r) ELSE o.fulfillment_holds END,
  paid_at=CASE WHEN @paid::boolean THEN coalesce(o.paid_at,clock_timestamp()) ELSE o.paid_at END,
  cancelled_at=CASE WHEN @order_state::text='cancelled' THEN coalesce(o.cancelled_at,clock_timestamp()) ELSE o.cancelled_at END,
  version=o.version+1,updated_at=now()
WHERE o.id = @order_id AND o.version = @expected_version
RETURNING o.version, coalesce(o.fulfillment_holds,'{}')::text[] AS fulfillment_holds;

-- name: RecordNativeCheckoutReceipt :exec
WITH note AS (
  INSERT INTO commerce.order_notes(order_id,event_key,author_kind,customer_visible,body,kind)
  SELECT @order_id,sqlc.arg(command_id)::uuid::text,'system',false,@note::text,@kind::text WHERE @note::text<>''
)
INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
VALUES(@order_id,@command_id,@action::text,'completed',@response::jsonb);

-- name: RecordNativePayment :execrows
-- The order's paid state, stock and version are written by the settle_paid
-- command in the checkout relay. This fact only adds the timeline entry; the
-- outbox receipt in the same transaction makes it once per event.
INSERT INTO commerce.order_notes(order_id,event_key,created_at,author_kind,customer_visible,body,kind)
SELECT o.id,sqlc.arg(event_key)::text,sqlc.arg(paid_at)::timestamptz,'system',false,'Payment captured','payment_captured'
FROM commerce.orders o WHERE o.id = @order_id;

-- name: PublishSettledCheckout :exec
SELECT commerce.publish_settled_checkout(@order_id::bigint);

-- name: LockRecoverableRestock :one
-- Lock the order first. Skip commands until every original location is
-- present and enough units remain deducted. Never recreate an owner.
-- Sort the cheap candidates before checking the full warehouse evidence.
-- The ordered subquery lets LIMIT stop after the first eligible, unlocked
-- order. Resume after the last attempted command even across timeouts.
SELECT locked.id AS order_id,candidate.command_id
FROM (
    SELECT p.order_id,p.command_id
    FROM commerce.stock_restock_pending p
    JOIN commerce.order_refunds r ON r.order_id=p.order_id AND r.ledger_refund_id=p.command_id
    LEFT JOIN commerce.stock_balances b ON b.owner_id=p.owner_id AND b.location_id=p.location_id
    WHERE r.restocked IS FALSE AND NOT (p.command_id=ANY(@skipped::uuid[]))
      AND NOT EXISTS (SELECT FROM commerce.store_settings WHERE inventory_locked)
    GROUP BY p.order_id,p.command_id HAVING bool_and(b.owner_id IS NOT NULL)
    ORDER BY (p.command_id <= sqlc.arg(cursor_id)::uuid),p.command_id
    OFFSET 0
) candidate
CROSS JOIN LATERAL (
    SELECT o.id FROM commerce.orders o
    WHERE o.id=candidate.order_id AND commerce.restock_ready(candidate.order_id,candidate.command_id)
    FOR UPDATE OF o SKIP LOCKED
) locked
LIMIT 1;

-- name: BoundRestockLockWait :exec
SELECT set_config('lock_timeout','250ms',true);

-- name: ReconcileRefundStock :many
-- Recheck the complete reservation before touching balances. An earlier
-- selection is not authority to spend a credit or bypass an inventory lock.
WITH verified AS MATERIALIZED (
    SELECT o.id FROM commerce.orders o
    WHERE o.id=sqlc.arg(order_id) AND commerce.valid_restock_sources(o.id)
    FOR UPDATE
), stock_policy AS MATERIALIZED (
    SELECT inventory_locked FROM commerce.store_settings FOR SHARE
), pending AS MATERIALIZED (
    SELECT p.* FROM commerce.stock_restock_pending p JOIN verified v ON v.id=p.order_id
    WHERE p.command_id=sqlc.arg(command_id)
    AND NOT EXISTS(SELECT FROM stock_policy WHERE inventory_locked)
    AND NOT EXISTS (
        SELECT FROM commerce.stock_restock_pending x
        LEFT JOIN commerce.order_lines l ON l.order_id=x.order_id AND l.id=x.line_id
        WHERE x.command_id=sqlc.arg(command_id)
        GROUP BY x.line_id,l.deducted_qty,l.owner_id HAVING sum(x.quantity)>coalesce(l.deducted_qty,0)
            OR bool_or(x.owner_id IS DISTINCT FROM l.owner_id))
    ORDER BY p.line_id,p.owner_id,p.location_id FOR UPDATE OF p
), held AS MATERIALIZED (
    SELECT b.owner_id,b.location_id,b.quantity FROM commerce.stock_balances b
    WHERE b.owner_id IN(SELECT p.owner_id FROM pending p)
    ORDER BY b.owner_id,b.location_id FOR NO KEY UPDATE
), adjustments AS (
    SELECT p.owner_id,p.location_id,sum(p.quantity)::bigint AS qty FROM pending p GROUP BY p.owner_id,p.location_id
), changed AS (
    UPDATE commerce.stock_balances b SET quantity=b.quantity+a.qty
    FROM adjustments a WHERE b.owner_id=a.owner_id AND b.location_id=a.location_id
    AND NOT EXISTS(SELECT FROM adjustments x WHERE NOT EXISTS(SELECT FROM held h
        WHERE h.owner_id=x.owner_id AND h.location_id=x.location_id))
    RETURNING b.owner_id,b.location_id,b.quantity,a.qty
), movements AS (
    INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id)
    SELECT c.owner_id,c.location_id,c.quantity-c.qty,c.quantity,
        (SELECT sum(h.quantity) FROM held h WHERE h.owner_id=c.owner_id)
        +(SELECT sum(x.qty) FROM changed x WHERE x.owner_id=c.owner_id),
        c.qty,'order_refunded','order',sqlc.arg(order_id)::bigint::text FROM changed c
), released AS (
    UPDATE commerce.order_lines l SET deducted_qty=l.deducted_qty-a.qty
    FROM (SELECT p.line_id,sum(p.quantity)::integer AS qty FROM pending p GROUP BY p.line_id) a
    WHERE l.order_id=sqlc.arg(order_id) AND l.id=a.line_id AND EXISTS(SELECT FROM changed)
), finished AS (
    UPDATE commerce.order_refunds r SET restocked=true
    WHERE r.order_id=sqlc.arg(order_id) AND r.ledger_refund_id=sqlc.arg(command_id) AND EXISTS(SELECT FROM changed)
), consumed AS (
    DELETE FROM commerce.stock_restock_pending p WHERE p.id IN(SELECT x.id FROM pending x) AND EXISTS(SELECT FROM changed)
)
SELECT DISTINCT c.owner_id FROM changed c;

-- name: CompanyCardCaptureMatches :one
-- Once a provider has captured funds, a later dispute, grant change or hold
-- must not hide that receipt. Match only the signed command's exact attempt.
SELECT EXISTS(
 SELECT FROM commerce.payment_capture_history c
 JOIN commerce.checkout_attempts a USING (checkout_id,quote_revision,attempt_id)
 JOIN commerce.orders o ON o.id=c.woo_order_id AND o.checkout_id::text=c.checkout_id
 WHERE c.checkout_id= @checkout::text AND c.quote_revision= @revision AND c.attempt_id= @attempt
 AND c.woo_order_id= @native_order AND a.woo_order_id=c.woo_order_id
 AND c.payment_reference= @reference::text AND a.provider_ref=c.payment_reference
 AND a.funds='captured' AND a.frozen_quote#>>'{Quote,payment_part}'= @payment_part::text
 AND o.funds_state='unpaid' AND o.payment_method='merqa_stripe' AND c.provider='stripe'
 AND o.price_decimals=c.currency_scale AND o.currency=c.currency
 AND c.captured_minor=(o.business_purchase->>(@payment_part::text||'_amount'))::numeric*power(10::numeric,o.price_decimals)
)::boolean;

-- name: PublishJobChanges :exec
SELECT commerce.publish_job_changes(@topic::text,@ids::bigint[]);
