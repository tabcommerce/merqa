-- name: ConsumeRefundWake :one
UPDATE commerce.payment_outbox o SET wake_hash=NULL
FROM commerce.payment_refunds r
WHERE o.event_id=sqlc.arg(event_id) AND o.digest=sqlc.arg(digest)
  AND o.topic='payment.recheck' AND o.state='working' AND o.due_at>clock_timestamp() AND o.wake_hash=sqlc.arg(wake_hash)::bytea
  AND o.business_key='refund:'||r.command_id::text
RETURNING r.receipt_id,r.command_id,r.expected_version,coalesce(r.refund_reference,'')::text AS reference,coalesce(o.job_id,0)::bigint AS job_id;

-- name: AttestRefundWake :execrows
UPDATE commerce.payment_outbox o SET recheck_resolved=true
FROM commerce.payment_refunds r
WHERE o.event_id=sqlc.arg(event_id) AND o.digest=sqlc.arg(digest)
  AND o.topic='payment.recheck' AND o.state='working' AND o.due_at>clock_timestamp() AND o.job_id=sqlc.arg(job_id)::bigint
  AND r.command_id=sqlc.arg(command_id) AND o.business_key='refund:'||r.command_id::text
  AND r.state IN ('failed','projected');

-- name: NotifiedRefund :one
-- Only Stripe names both the merchant account and original payment in the notice.
SELECT r.receipt_id,r.command_id
FROM commerce.payment_captures c JOIN commerce.payment_refunds r ON r.receipt_id=c.id
WHERE c.provider='stripe' AND c.provider=sqlc.arg(provider) AND c.mode=sqlc.arg(mode)
  AND c.merchant=sqlc.arg(merchant) AND c.payment_reference=sqlc.arg(payment)::text
  AND r.kind='online' AND r.state='pending' AND r.dispatch_started
  AND (sqlc.arg(refund)::text='' OR r.refund_reference IS NULL OR r.refund_reference=sqlc.arg(refund)::text);

-- name: NotifiedStripeCapture :one
-- UNIQUE(provider,mode,merchant,payment_reference) identifies at most one original capture.
SELECT (SELECT store_id FROM public.store_identity)::uuid AS identity,c.id,c.source,c.checkout_id,c.quote_revision,c.attempt_id,c.connection_generation,c.currency,c.captured_minor,c.dispute_revision,c.dispute_observation_seq
FROM commerce.payment_captures c
WHERE c.provider='stripe' AND c.mode=sqlc.arg(mode) AND c.merchant=sqlc.arg(merchant) AND c.payment_reference=sqlc.arg(payment);

-- name: RecordCaptureDisputes :one
-- Even an unchanged complete read fences older in-flight observations. Only a
-- change of decision content invalidates the financial window or wakes a hold.
WITH observed AS (
UPDATE commerce.payment_captures c
SET dispute_observation_seq=c.dispute_observation_seq+1,
    dispute_revision=CASE WHEN c.disputes<>sqlc.arg(decisions)::jsonb THEN c.dispute_revision+1 ELSE c.dispute_revision END,
    disputes=sqlc.arg(decisions)::jsonb
WHERE c.id=$1 AND c.dispute_revision=sqlc.arg(revision) AND c.dispute_observation_seq=sqlc.arg(observation_seq)
  AND NOT EXISTS (SELECT FROM jsonb_object_keys(c.disputes) k WHERE NOT (sqlc.arg(decisions)::jsonb ? k))
RETURNING c.checkout_id,c.disputes
), stopped AS (
 UPDATE commerce.purchase_contracts AS contract
 SET status='paused',version=contract.version+1,block_reason='dispute',updated_at=now()
 FROM observed o JOIN commerce.purchase_cycles y ON y.checkout_id=o.checkout_id
 WHERE contract.id=y.contract_id AND contract.status<>'cancelled' AND contract.block_reason<>'dispute'
 AND jsonb_path_exists(o.disputes,'$.* ? (@ != "cleared")')
 RETURNING contract.id,contract.version,y.cycle
), audited AS (
 INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor,reason)
 SELECT id,version,cycle,'attention','payments','dispute' FROM stopped
)
SELECT count(*)::bigint AS applied FROM observed;
