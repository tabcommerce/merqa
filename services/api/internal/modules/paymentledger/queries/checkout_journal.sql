-- name: LockCheckoutCreation :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(checkout)::text, 93872));

-- name: InsertCheckoutAttempt :execrows
-- The row names no installation: commerce.bind_native_checkout binds it to the
-- store's own payable order for this checkout, or refuses the insert.
INSERT INTO commerce.checkout_attempts(checkout_id,quote_revision,attempt_id,source,generation,
 frozen_quote,inventory_identity,cart_change_id,abandon_at,provider,mode,merchant,connection_generation,
 consent_subject,consent_version,consent_purpose,consent_granted)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
ON CONFLICT DO NOTHING;

-- name: InsertInitialPrepare :execrows
INSERT INTO commerce.checkout_commands(checkout_id,quote_revision,attempt_id,command_id,semantic_digest,operation,expected_version,actor)
VALUES($1,$2,$3,$4,$5,'prepare',1,'storefront')
ON CONFLICT DO NOTHING;

-- name: OriginalPrepareDigest :one
SELECT semantic_digest FROM commerce.checkout_commands
WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3 AND command_id=$4 AND operation='prepare';

-- name: LockCheckoutAttempt :one
SELECT (SELECT store_id FROM public.store_identity)::uuid AS identity,checkout_id,quote_revision,attempt_id,source,generation,frozen_quote,inventory_identity,
       abandon_at,provider,mode,merchant,connection_generation,provider_ref,woo_order_id,order_version,version,
       funds,stock,projection,eligibility,ledger_checkpoint FROM commerce.checkout_attempts
WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3 FOR NO KEY UPDATE;

-- name: CheckoutClock :one
SELECT clock_timestamp()::timestamptz;

-- name: CheckoutPrepareIdentity :one
SELECT command_id,semantic_digest FROM commerce.checkout_commands
WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3 AND operation='prepare';

-- name: JournalCheckoutAction :execrows
INSERT INTO commerce.checkout_commands(checkout_id,quote_revision,attempt_id,command_id,semantic_digest,operation,expected_version,actor)
VALUES($1,$2,$3,$4,$5,$6,$7,'payments') ON CONFLICT DO NOTHING;

-- name: LeaseCheckoutAction :execrows
UPDATE commerce.checkout_commands SET state='claimed',native_permit_hash=NULL,native_claimed=false,lease_id=sqlc.arg(lease_id),lease_until=sqlc.arg(lease_until)
WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3 AND command_id=$4 AND semantic_digest=$5
  AND (state IN ('pending','uncertain') OR (state='claimed' AND lease_until<=clock_timestamp()));

-- name: SaveCheckoutCheckpoint :execrows
UPDATE commerce.checkout_attempts AS a SET funds=sqlc.arg(funds),stock=sqlc.arg(stock),projection=sqlc.arg(projection),eligibility=sqlc.arg(eligibility),
    version=version+1,ledger_checkpoint=sqlc.arg(checkpoint),provider_ref=COALESCE(sqlc.narg(provider_ref),provider_ref),
    woo_order_id=COALESCE(sqlc.narg(woo_order_id),woo_order_id),order_version=COALESCE(sqlc.narg(order_version),order_version)
WHERE a.checkout_id=$1 AND a.quote_revision=$2 AND a.attempt_id=$3 AND a.version=sqlc.arg(expected_version)
    AND (provider_ref IS NULL OR sqlc.narg(provider_ref)::text IS NULL OR provider_ref=sqlc.narg(provider_ref) OR
      (a.provider='paypal' AND sqlc.arg(funds)::text='captured' AND EXISTS(SELECT FROM commerce.payment_captures p
       WHERE (p.checkout_id,p.quote_revision,p.attempt_id,p.provider_order,p.payment_reference)=
             (a.checkout_id,a.quote_revision,a.attempt_id,a.provider_ref,sqlc.narg(provider_ref)::text))))
    AND (woo_order_id IS NULL OR sqlc.narg(woo_order_id)::bigint IS NULL OR woo_order_id=sqlc.narg(woo_order_id))
    AND (order_version IS NULL OR sqlc.narg(order_version)::bigint IS NULL OR order_version<=sqlc.narg(order_version));

-- name: FinishCheckoutAction :execrows
UPDATE commerce.checkout_commands SET state=sqlc.arg(state),native_permit_hash=NULL,native_claimed=false,lease_id=NULL,lease_until=NULL,
       completed_at=CASE WHEN sqlc.arg(state)::text='completed' THEN clock_timestamp() END,
       provider_receipt=COALESCE(sqlc.narg(provider_receipt),provider_receipt),woo_receipt=COALESCE(sqlc.narg(woo_receipt),woo_receipt)
WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3 AND command_id=$4
    AND state='claimed' AND lease_id=sqlc.arg(lease_id) AND lease_until>clock_timestamp();

-- name: RecordCheckoutCapture :execrows
INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,
    payment_reference,provider_order,currency,captured_minor,woo_order_id,order_version,currency_scale,original_lines)
SELECT sqlc.arg(receipt_id)::uuid,a.source,a.checkout_id,a.quote_revision,a.attempt_id,a.provider,a.mode,a.merchant,a.connection_generation,
    sqlc.arg(reference)::text,sqlc.narg(provider_order)::text,sqlc.arg(currency)::text,sqlc.arg(amount)::bigint,a.woo_order_id,a.order_version,sqlc.arg(scale)::smallint,c.woo_receipt->'original_lines'
FROM commerce.checkout_attempts a
JOIN commerce.checkout_commands c USING(checkout_id,quote_revision,attempt_id)
WHERE c.operation='prepare' AND c.state='completed' AND jsonb_typeof(c.woo_receipt->'original_lines')='object' AND a.checkout_id=$1 AND a.quote_revision=$2 AND a.attempt_id=$3 AND a.woo_order_id IS NOT NULL AND a.order_version IS NOT NULL;

-- name: AdvanceCheckoutCaptureProjection :execrows
UPDATE commerce.payment_captures SET order_version=sqlc.arg(new_version),woo_hold_reasons=sqlc.arg(reasons)::text[]
WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3 AND woo_order_id=sqlc.arg(woo_order_id)
    AND order_version=sqlc.arg(prior_version) AND sqlc.arg(new_version)::bigint>order_version;

-- name: PublishCheckoutOrderFact :execrows
INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body)
VALUES(sqlc.arg(event_id)::uuid,sqlc.arg(topic)::text,sqlc.arg(business_key)::text,
    convert_to(jsonb_build_object('version',1,'id',sqlc.arg(event_id)::uuid,'store_id',(SELECT store_id FROM public.store_identity),
    'type',sqlc.arg(topic)::text,'time',clock_timestamp(),'origin','platform','resource',jsonb_build_object('kind','order','id',sqlc.arg(order_id)::text))::text,'UTF8'))
ON CONFLICT(topic,business_key) DO NOTHING;

-- name: CheckoutCommandCreated :one
SELECT created_at FROM commerce.checkout_commands
WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3 AND command_id=$4;

-- name: PermitNativeCheckout :execrows
UPDATE commerce.checkout_commands SET native_permit_hash=sqlc.arg(permit)::bytea
WHERE command_id=$1 AND state='claimed' AND lease_id=sqlc.arg(lease_id)
    AND operation IN ('prepare','renew','settle_accepted','settle_failed','settle_paid','release','woo_state','replenish','approve_discrepancy')
    AND lease_until>clock_timestamp() AND native_permit_hash IS NULL;

-- name: DueCheckoutService :many
-- Rotate across unresolved original identities. The per-attempt CAS lease is
-- acquired separately; this list authorizes no financial or native operation.
SELECT (SELECT store_id FROM public.store_identity)::uuid AS identity, checkout_id, quote_revision, attempt_id,version FROM commerce.checkout_attempts a
WHERE (checkout_id,quote_revision,attempt_id) > (@after_checkout::text,@after_revision::bigint,@after_attempt::bigint)
  AND ((funds IN ('processing','requires_action')) OR (funds='captured' AND projection NOT IN ('paid','deposit_received','mismatch') AND stock<>'stock_shortfall')
    OR (funds IN ('failed','cancelled') AND stock NOT IN ('none','released'))
    -- Direct credentials have no callback. A later authenticated read can
    -- still prove capture after the native reservation was released. Coalesce
    -- missed checkpoints into one read. The scheduler's safety sweep also
    -- visits these after quiescence, without keeping the fast timer alive.
    OR (funds IN ('failed','cancelled') AND stock='released' AND provider_ref IS NOT NULL AND woo_order_id IS NOT NULL
      AND EXISTS (SELECT FROM commerce.payment_grants g WHERE g.sealed IS NOT NULL AND
        (g.provider,g.mode,g.generation,g.source,g.merchant)=(a.provider,a.mode,a.connection_generation,a.source,a.merchant))
      AND EXISTS (
        SELECT FROM commerce.checkout_commands c
        WHERE (c.checkout_id,c.quote_revision,c.attempt_id)=(a.checkout_id,a.quote_revision,a.attempt_id)
          AND c.operation IN ('release','settle_failed') AND c.state='completed'
          AND c.completed_at BETWEEN now()-interval '8 days' AND now()-interval '1 minute'
          AND NOT EXISTS (
            SELECT FROM commerce.checkout_commands p
            WHERE (p.checkout_id,p.quote_revision,p.attempt_id)=(c.checkout_id,c.quote_revision,c.attempt_id)
              AND p.operation='provider_state' AND p.state='completed'
              AND p.completed_at >= c.completed_at + CASE
                WHEN c.completed_at<=now()-interval '7 days' THEN interval '7 days'
                WHEN c.completed_at<=now()-interval '24 hours' THEN interval '24 hours'
                WHEN c.completed_at<=now()-interval '1 hour' THEN interval '1 hour'
                ELSE interval '1 minute' END)))
    OR (funds='unpaid' AND (version>1 OR created_at + interval '15 minutes'<=clock_timestamp())))
ORDER BY checkout_id,quote_revision,attempt_id LIMIT 16;

-- name: CheckoutFinancialDispatchExists :one
SELECT EXISTS(SELECT FROM commerce.checkout_commands
WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3 AND operation IN ('charge','capture','provider_state'));

-- name: CheckoutWalletParent :one
SELECT provider_order::text FROM commerce.payment_captures WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3
AND provider='paypal' AND payment_reference=$4;

-- name: LiveWalletCapture :one
SELECT EXISTS(SELECT FROM commerce.checkout_commands c JOIN commerce.checkout_attempts a USING(checkout_id,quote_revision,attempt_id)
 WHERE c.checkout_id=$1 AND c.quote_revision=$2 AND c.attempt_id=$3 AND c.command_id=$4 AND c.lease_id=$5
 AND c.operation='capture' AND c.state='claimed' AND c.lease_until>clock_timestamp() AND a.provider='paypal'
 AND a.funds='requires_action' AND a.stock='reserved' AND a.projection='pending' AND a.provider_ref=$6
 AND a.woo_order_id=$7 AND a.order_version=$8 AND a.version=$9)::boolean;

-- name: RecordWalletHoldVersion :execrows
UPDATE commerce.checkout_attempts SET order_version=sqlc.arg(new_version)::bigint WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3
 AND version=sqlc.arg(journal_version)::bigint AND order_version=sqlc.arg(prior_version)::bigint AND provider='paypal' AND stock='reserved' AND funds='requires_action';

-- name: RememberCheckoutProviderReference :execrows
UPDATE commerce.checkout_attempts a SET provider_ref = @reference::text FROM commerce.checkout_commands c
WHERE a.checkout_id = @checkout_id AND a.quote_revision = @revision AND a.attempt_id = @attempt
AND (a.checkout_id,a.quote_revision,a.attempt_id)=(c.checkout_id,c.quote_revision,c.attempt_id)
AND a.funds='unpaid' AND a.version = @version AND (a.provider_ref IS NULL OR a.provider_ref = @reference)
AND c.command_id = @command AND c.lease_id = @lease AND c.state='claimed' AND c.operation='charge' AND c.lease_until>clock_timestamp();

-- name: JournalWalletRenewal :execrows
INSERT INTO commerce.checkout_commands(checkout_id,quote_revision,attempt_id,command_id,semantic_digest,operation,expected_version,expected_order_version,actor,reason)
VALUES($1,$2,$3,$4,$5,'renew',$6,$7,'payments',$8) ON CONFLICT DO NOTHING;

-- name: OriginalWalletRenewal :one
SELECT command_id,semantic_digest,state,expected_order_version,created_at,woo_receipt
FROM commerce.checkout_commands WHERE checkout_id=$1 AND quote_revision=$2 AND attempt_id=$3
AND actor='payments' AND operation='renew' AND reason=$4 ORDER BY created_at DESC,command_id DESC LIMIT 1;
