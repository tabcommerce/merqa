-- name: CaptureWindowTarget :one
-- Bind the external authority read to the original account, payment and current lifecycle.
SELECT (SELECT store_id FROM public.store_identity)::uuid AS identity,s.epoch,c.dispute_revision,c.source,c.provider,c.mode,c.merchant,c.connection_generation,
       c.checkout_id,c.quote_revision,c.attempt_id,c.currency,c.captured_minor,
       c.payment_reference,coalesce(c.provider_order,'')::text AS provider_order
FROM commerce.payment_captures c CROSS JOIN commerce.payment_drain_status s
WHERE c.id=$1;

-- name: RecordClosedCaptureWindows :execrows
UPDATE commerce.payment_captures c SET window_epoch=s.epoch,window_revision=c.dispute_revision,
    window_method=sqlc.arg(method)::text,refund_closed_at=sqlc.arg(refund_at)::timestamptz,
    dispute_closed_at=sqlc.arg(dispute_at)::timestamptz
FROM commerce.payment_drain_status s
WHERE c.id=sqlc.arg(receipt_id)
  AND s.epoch=sqlc.arg(epoch) AND c.dispute_revision=sqlc.arg(revision)
  AND (c.window_epoch IS NULL OR c.window_epoch<=s.epoch)
  AND sqlc.arg(refund_at)<=statement_timestamp() AND sqlc.arg(dispute_at)<=statement_timestamp()
  AND (c.provider,sqlc.arg(method)) IN (('stripe','card'),('mollie','ideal'),('paypal','paypal'));
