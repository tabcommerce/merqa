-- name: PaymentClock :one
SELECT floor(extract(epoch FROM statement_timestamp()))::bigint AS unix_seconds;

-- name: LockRefundCapture :one
SELECT currency,captured_minor,original_lines,provider,checkout_id,order_version,
       jsonb_path_exists(disputes,'$.* ? (@ != "cleared")')::boolean AS disputed FROM commerce.payment_captures
WHERE id=$1 FOR NO KEY UPDATE;

-- name: InsertRefundRecheck :exec
INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body)
VALUES(sqlc.arg(event_id)::uuid,'payment.recheck','refund:'||sqlc.arg(command_id)::text,
       convert_to(jsonb_build_object('version',1,'id',sqlc.arg(event_id)::uuid,'store_id',(SELECT store_id FROM public.store_identity),
           'type','payment.recheck','time',now(),'origin','platform',
           'resource',jsonb_build_object('kind','checkout','id',sqlc.arg(checkout_id)::text))::text,'UTF8'));

-- name: FindRefundCommand :one
SELECT receipt_id,intent_digest,amount_minor,prior_refunded,state,
       EXISTS (SELECT FROM commerce.payment_outbox o WHERE o.topic='payment.recheck' AND o.business_key='refund:'||r.command_id::text) AS has_wake
FROM commerce.payment_refunds r
WHERE command_id=$1;

-- name: RefundDispatch :one
SELECT (SELECT store_id FROM public.store_identity)::uuid AS identity,c.source,c.checkout_id,c.quote_revision,c.attempt_id,c.provider,c.mode,c.merchant,c.connection_generation,
       c.payment_reference,COALESCE(c.provider_order,'')::text AS provider_order,c.currency,c.captured_minor,
       r.amount_minor,r.prior_refunded,r.kind,r.state,r.dispatch_started,COALESCE(r.refund_reference,'')::text AS refund_reference,
       (r.resend_after IS NOT NULL)::boolean AS deferred,
       COALESCE(ceil(extract(epoch FROM r.resend_after-statement_timestamp())),0)::bigint AS resend_seconds
FROM commerce.payment_captures c JOIN commerce.payment_refunds r ON r.receipt_id=c.id
WHERE r.receipt_id=$1 AND r.command_id=$2;

-- name: StartRefundDispatch :execrows
WITH available AS (
    SELECT p.id FROM commerce.payment_captures p JOIN commerce.payment_grants g
      ON (g.provider,g.mode,g.generation,g.source,g.merchant)=(p.provider,p.mode,p.connection_generation,p.source,p.merchant)
    JOIN commerce.payment_refunds cmd ON cmd.receipt_id=p.id AND cmd.command_id=sqlc.arg(command_id)
    WHERE p.id=sqlc.arg(receipt_id) AND g.sealed IS NOT NULL
      AND NOT jsonb_path_exists(p.disputes,'$.* ? (@ != "cleared")') FOR NO KEY UPDATE OF p,cmd FOR SHARE OF g
)
UPDATE commerce.payment_refunds r SET dispatch_started=true,resend_after=NULL FROM available c
WHERE r.receipt_id=c.id AND r.command_id=sqlc.arg(command_id) AND r.kind='online' AND r.state='pending'
  AND r.refund_reference IS NULL AND (NOT r.dispatch_started OR r.resend_after<=statement_timestamp());

-- name: DeferRefundDispatch :execrows
-- The provider answered the one POST with a rate limit: nothing was created.
-- The fence and the claim stay; this is the only permission to send again.
UPDATE commerce.payment_refunds SET resend_after=statement_timestamp()+make_interval(secs=>sqlc.arg(seconds)::int)
WHERE receipt_id=sqlc.arg(receipt_id) AND command_id=sqlc.arg(command_id)
  AND kind='online' AND state='pending' AND dispatch_started AND refund_reference IS NULL AND resend_after IS NULL;

-- name: AbandonUnsentRefund :execrows
-- A generation is never re-enrolled, so owner revocation and provider refusal are
-- final; a renewable access token running out is neither. A missing row or an
-- unfinished enrollment is not that evidence; neither is a started dispatch,
-- unless the provider answered that send with a rate limit: it created nothing,
-- and resend_after stays set until the next send takes the fence again.
UPDATE commerce.payment_refunds r SET state='failed'
FROM commerce.payment_captures p JOIN commerce.payment_grants g
  ON (g.provider,g.mode,g.generation,g.source,g.merchant)=(p.provider,p.mode,p.connection_generation,p.source,p.merchant)
WHERE r.receipt_id=sqlc.arg(receipt_id) AND r.command_id=sqlc.arg(command_id)
  AND p.id=r.receipt_id
  AND r.kind='online' AND r.state='pending' AND (NOT r.dispatch_started OR r.resend_after IS NOT NULL) AND r.refund_reference IS NULL
  AND g.ended IS NOT NULL;

-- name: FailUndeliveredRefund :execrows
-- No refund exists at the provider and this intent will never create one:
-- either the send in hand never took the fence (not fenced: nothing was ever
-- sent, or the last send was answered with a rate limit and resend_after is
-- still set), or the provider refused the one POST (fenced, no reference). The
-- row lock is the fence's, so neither races a send: a send that wins the fence
-- clears resend_after and this no longer matches.
UPDATE commerce.payment_refunds SET state='failed'
WHERE receipt_id=sqlc.arg(receipt_id) AND command_id=sqlc.arg(command_id)
  AND kind='online' AND state='pending' AND refund_reference IS NULL
  AND CASE WHEN sqlc.arg(fenced)::boolean THEN dispatch_started ELSE (NOT dispatch_started OR resend_after IS NOT NULL) END;

-- name: RememberRefundReference :execrows
-- A refund found before a resend is kept without the fence, so the row's own
-- state is the guard: an intent that ended meanwhile takes no new reference.
UPDATE commerce.payment_refunds SET refund_reference=sqlc.arg(reference)::text
WHERE receipt_id=sqlc.arg(receipt_id) AND command_id=sqlc.arg(command_id)
  AND dispatch_started AND ((refund_reference IS NULL AND state='pending') OR refund_reference=sqlc.arg(reference));

-- name: RefundAllocations :many
SELECT lines,amount_minor,state FROM commerce.payment_refunds
WHERE receipt_id=$1 AND state <> 'failed';

-- name: InsertRefundCommand :exec
INSERT INTO commerce.payment_refunds(command_id,receipt_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,expected_version)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,NULLIF(sqlc.arg(reference)::text,''),sqlc.narg(expected_version));

-- name: AdvanceRefundVersion :execrows
-- Jobs' witness of the written refund moves the receipt to the order version it
-- saw, never backwards, and only when both sides agree on the refunds before it.
UPDATE commerce.payment_captures c SET order_version=greatest(c.order_version,sqlc.arg(observed_version)::bigint)
WHERE c.id=$1 AND c.woo_order_id=$2 AND c.order_version IS NOT NULL
  AND sqlc.arg(prior_refunds_sha256)::text=(SELECT encode(sha256(convert_to(coalesce(string_agg(r.woo_refund_id::text,',' ORDER BY r.woo_refund_id),''),'UTF8')),'hex')
      FROM commerce.payment_refunds r WHERE r.receipt_id=c.id AND r.state='projected');

-- name: RecordProviderRefund :execrows
UPDATE commerce.payment_refunds r
SET refund_reference=sqlc.arg(reference)::text,
    state=CASE WHEN r.state='projected' THEN r.state ELSE sqlc.arg(outcome)::text END
FROM commerce.payment_captures c
WHERE r.receipt_id=sqlc.arg(receipt_id) AND r.command_id=sqlc.arg(command_id)
  AND c.id=r.receipt_id AND c.currency=sqlc.arg(currency)
  AND r.kind='online' AND r.amount_minor=sqlc.arg(amount_minor)
  AND (r.refund_reference IS NULL OR r.refund_reference=sqlc.arg(reference))
  AND (r.state='pending' OR r.state=sqlc.arg(outcome) OR (r.state='projected' AND sqlc.arg(outcome)='confirmed'));

-- name: NativeRefundAlreadyProjected :one
SELECT EXISTS(SELECT FROM commerce.payment_refunds r
    JOIN commerce.payment_captures c ON c.id=r.receipt_id
    WHERE r.receipt_id=sqlc.arg(receipt_id) AND r.command_id=sqlc.arg(command_id)
      AND r.state='projected' AND r.woo_refund_id=sqlc.arg(native_id)::bigint
      AND c.woo_order_id=sqlc.arg(order_id)::bigint AND coalesce(r.refund_reference,'')=sqlc.arg(reference)::text);

-- name: RecordNativeRefund :execrows
WITH projected AS (
    UPDATE commerce.payment_refunds r SET state='projected', woo_refund_id=sqlc.arg(native_id)::bigint
    FROM commerce.payment_captures c
    WHERE r.receipt_id=sqlc.arg(receipt_id) AND r.command_id=sqlc.arg(command_id)
      AND c.id=r.receipt_id AND c.woo_order_id=sqlc.arg(order_id)::bigint
      AND r.state='confirmed' AND coalesce(r.refund_reference,'')=sqlc.arg(reference)::text
      AND NOT EXISTS (SELECT FROM commerce.payment_refunds prior WHERE prior.receipt_id=r.receipt_id
                      AND prior.woo_refund_id=sqlc.arg(native_id)::bigint)
    RETURNING r.command_id,c.woo_order_id,r.woo_refund_id
)
INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body)
SELECT sqlc.arg(event_id)::uuid,'order.refunded','refund:'||p.command_id::text,
    convert_to(jsonb_build_object('version',1,'id',sqlc.arg(event_id)::uuid,'store_id',(SELECT store_id FROM public.store_identity),'time',now(),
       'origin','platform','type','order.refunded','resource',jsonb_build_object('kind','order',
       'id',p.woo_order_id::text,'refund_id',p.woo_refund_id::text))::text,'UTF8') FROM projected p;
