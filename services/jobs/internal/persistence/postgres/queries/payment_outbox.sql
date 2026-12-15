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
UPDATE commerce.payment_outbox SET wake_hash=NULL,
 state=CASE WHEN sqlc.arg(state)::text='done' AND topic='payment.recheck' AND NOT recheck_resolved THEN 'ready' ELSE sqlc.arg(state) END,
 recheck_attempts=CASE WHEN sqlc.arg(state) IN ('done','ready') AND topic='payment.recheck' AND NOT recheck_resolved THEN least(recheck_attempts+1,1000) ELSE recheck_attempts END,
 due_at=now()+make_interval(secs=>CASE WHEN sqlc.arg(state) IN ('done','ready') AND topic='payment.recheck' AND NOT recheck_resolved
   THEN greatest(sqlc.arg(seconds)::int,least(900,60*(1<<least(recheck_attempts,4)::int))) ELSE sqlc.arg(seconds)::int END)
WHERE event_id = @event_id AND digest = @digest AND job_id=sqlc.arg(job)::bigint AND state='working' AND due_at>now() RETURNING state;

-- name: PaymentFactReceipt :one
SELECT digest FROM commerce.payment_outbox_receipts WHERE event_id = @event_id AND consumer='payment_outbox';

-- name: RecordPaymentFact :exec
INSERT INTO commerce.payment_outbox_receipts(event_id,digest,consumer) VALUES(@event_id,@digest,'payment_outbox');

-- name: RedrivePaymentFact :execrows
UPDATE commerce.payment_outbox SET state='ready',due_at=now() WHERE (SELECT store_id FROM public.store_identity) = @expected_identity::uuid AND event_id = @event_id AND digest = @digest AND state='quarantined';

-- name: ApplyNativeRefund :one
WITH work AS MATERIALIZED (
 SELECT p.*,h.kind,o.id AS native_order,o.version AS order_version,o.price_decimals,
   coalesce(o.refunded_total,0) AS refunded,o.total_amount,
   coalesce((intent.response->>'Restock')::boolean,false) AS restock,intent.response->>'Reason' AS reason
 FROM commerce.payment_refund_work p
 JOIN commerce.jobs_payment_refund_history h ON h.command_id=p.command_id
 JOIN commerce.orders o ON o.checkout_id::text=p.checkout_id
   AND o.provider_reference=p.payment_reference AND o.currency=p.currency
 LEFT JOIN commerce.order_operation_receipts intent ON intent.order_id=o.id
   AND intent.action='order.refund.request' AND intent.response->>'Command'=p.command_id::text
 WHERE p.event_id = @event_id AND p.digest = @digest AND p.wake_hash = @wake_hash::bytea
 AND h.state='confirmed' AND h.expected_version=p.expected_version
), changed AS (
 UPDATE commerce.orders o SET refunded_total=w.refunded+w.amount_minor/power(10::numeric,w.price_decimals),
 funds_state=CASE WHEN w.amount_minor=w.remaining THEN 'refunded' ELSE 'partially_refunded' END,
 version=o.version+1,updated_at=now()
 FROM work w WHERE o.id=w.native_order AND o.version=w.expected_version
 AND w.price_decimals BETWEEN 0 AND 6 AND w.amount_minor<=w.remaining
 AND w.refunded*power(10::numeric,w.price_decimals)=w.captured_minor-w.remaining
 AND w.total_amount*power(10::numeric,w.price_decimals)=w.captured_minor
 AND NOT EXISTS(SELECT FROM commerce.order_operation_receipts r WHERE r.intent_key=w.command_id)
 RETURNING o.id,o.version
), planned AS (
 -- The tail of each fulfillment plan is still deducted after earlier returns.
 SELECT plan.line_id,plan.owner_id,coalesce(plan.location_id,0) AS location_id,plan.quantity,
   sum(plan.quantity) OVER (PARTITION BY plan.line_id ORDER BY plan.position DESC) AS end_from_tail,
   l.deducted_qty, (w.lines->plan.line_id::text->>'quantity')::bigint AS requested
 FROM changed c JOIN work w ON w.restock
 JOIN commerce.order_fulfillment_plans plan ON plan.order_id=c.id
 JOIN commerce.order_lines l ON l.order_id=c.id AND l.id=plan.line_id
 WHERE plan.owner_id IS NOT NULL AND NOT coalesce(plan.backorder,false) AND plan.quantity>0
   AND (w.lines->plan.line_id::text->>'quantity')::bigint>0 AND l.deducted_qty>0
), returned AS (
 SELECT plan.*,greatest(0, least(plan.deducted_qty,plan.end_from_tail)
     - greatest(0,plan.end_from_tail-plan.quantity,plan.deducted_qty-plan.requested)) AS units
 FROM planned plan
), locked_balances AS MATERIALIZED (
 -- Read each affected owner's balances under the same ordered locks used to
 -- compute its movement total, including locations with no returned units.
 SELECT b.owner_id,b.location_id,b.quantity
 FROM commerce.stock_balances b
 WHERE b.owner_id IN (SELECT r.owner_id FROM returned r WHERE r.units>0)
 ORDER BY b.owner_id,b.location_id FOR NO KEY UPDATE OF b
), balances AS (
 UPDATE commerce.stock_balances b SET quantity=b.quantity+r.units
 FROM (SELECT owner_id,location_id,sum(units) AS units FROM returned WHERE units>0 GROUP BY owner_id,location_id) r
 JOIN locked_balances held ON held.owner_id=r.owner_id AND held.location_id=r.location_id
 WHERE b.owner_id=r.owner_id AND b.location_id=r.location_id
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
), shipping AS (
 UPDATE commerce.order_shipping_lines s SET refunded_total=coalesce(s.refunded_total,0)+(a.value->>'net')::numeric/power(10::numeric,w.price_decimals),
 refunded_tax=coalesce(s.refunded_tax,0)+coalesce((SELECT sum(t.value::bigint) FROM jsonb_each_text(nullif(a.value->'taxes','null'::jsonb)) t),0)/power(10::numeric,w.price_decimals)
 FROM work w CROSS JOIN changed c, LATERAL jsonb_each(w.lines) a
 WHERE s.order_id=c.id AND a.key=(-s.id)::text
), refund AS (
 INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,kind,provider_reference,amount,lines,reason,restocked)
 SELECT c.id,w.command_id,w.kind,w.refund_reference,w.amount_minor/power(10::numeric,w.price_decimals),w.lines,w.reason,EXISTS(SELECT FROM balances)
 FROM work w CROSS JOIN changed c RETURNING order_id,id
), timeline AS (
 INSERT INTO commerce.order_notes(order_id,event_key,author_kind,customer_visible,body,kind)
 SELECT c.id,w.command_id::text,'system',false,'Refund recorded','refund_settled'
 FROM work w CROSS JOIN changed c
), receipt AS (
 INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 SELECT c.id,w.command_id,'payment.refund','completed',
 jsonb_build_object('command_id',w.command_id,'order_id',c.id,'refund_id',f.id,'version',c.version,'observed_version',c.version,
 'prior_refunds_sha256',(SELECT encode(sha256(convert_to(coalesce(string_agg(r.id::text,',' ORDER BY r.id),''),'UTF8')),'hex')
 FROM commerce.order_refunds r WHERE r.order_id=c.id AND r.ledger_refund_id IS NOT NULL))
 FROM work w CROSS JOIN changed c JOIN refund f ON f.order_id=c.id
 RETURNING response
)
SELECT response, ARRAY(SELECT DISTINCT owner_id FROM balances)::bigint[] AS owners FROM receipt UNION ALL
SELECT r.response || jsonb_build_object('observed_version',w.order_version), '{}'::bigint[] FROM work w
JOIN commerce.order_operation_receipts r ON r.intent_key=w.command_id AND r.order_id=w.native_order
WHERE r.action='payment.refund' AND r.status='completed';

-- name: OriginalHoldProjection :one
SELECT p.event_id, o.id AS order_id, p.hold_version::bigint AS version, p.hold_required::boolean AS required
FROM commerce.payment_hold_work p JOIN commerce.orders o ON o.checkout_id::text=p.checkout_id AND o.provider_reference=p.payment_reference
WHERE p.event_id = @event_id AND p.digest = @digest AND p.wake_hash = @wake_hash::bytea;

-- name: ApplyNativeHold :one
WITH work AS MATERIALIZED (
 SELECT p.*,o.id,o.version FROM commerce.payment_hold_work p JOIN commerce.orders o ON o.checkout_id::text=p.checkout_id AND o.provider_reference=p.payment_reference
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
SELECT o.id, o.version, coalesce(o.number,'')::text AS number, coalesce(o.order_state,'')::text AS order_state,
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
WHERE (b.owner_id, b.location_id) IN (SELECT p.owner_id, coalesce(p.location_id,0) FROM commerce.order_fulfillment_plans p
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
  WHERE h.expires_at>clock_timestamp() AND h.order_id IS DISTINCT FROM @order_id::bigint
  GROUP BY h.owner_id, coalesce(h.location_id,0)
), covered AS (
  SELECT NOT EXISTS (SELECT FROM plan p
    LEFT JOIN commerce.stock_balances b ON b.owner_id=p.owner_id AND b.location_id=p.location_id
    LEFT JOIN held h ON h.owner_id=p.owner_id AND h.location_id=p.location_id
    WHERE coalesce(b.quantity,0)-coalesce(h.quantity,0) < p.quantity) AS ok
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
WITH plan AS (
  SELECT p.owner_id, coalesce(p.location_id,0)::bigint AS location_id, sum(p.quantity)::bigint AS quantity
  FROM commerce.order_fulfillment_plans p
  WHERE p.order_id = @order_id AND p.owner_id IS NOT NULL AND NOT coalesce(p.backorder,false) AND p.quantity>0
  GROUP BY p.owner_id, coalesce(p.location_id,0)
), short AS (
  SELECT EXISTS (SELECT FROM plan p
    LEFT JOIN commerce.stock_balances b ON b.owner_id=p.owner_id AND b.location_id=p.location_id
    WHERE coalesce(b.quantity,0) - coalesce((SELECT sum(h.quantity) FROM commerce.stock_holds h
      WHERE h.order_id IS DISTINCT FROM @order_id::bigint AND h.expires_at>clock_timestamp()
        AND h.owner_id=p.owner_id AND coalesce(h.location_id,0)=p.location_id),0) < p.quantity) AS missing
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
  UPDATE commerce.order_lines l SET deducted_qty=l.quantity FROM short s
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
