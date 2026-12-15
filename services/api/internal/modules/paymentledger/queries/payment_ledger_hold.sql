-- name: LockHoldWake :one
SELECT c.id,c.woo_order_id,c.order_version,o.hold_version,o.hold_required::boolean AS required,
    EXISTS (SELECT FROM jsonb_each_text(c.disputes) d WHERE d.value IS DISTINCT FROM 'cleared')::boolean AS disputed
FROM commerce.payment_outbox o JOIN commerce.payment_captures c ON c.id=o.hold_receipt
WHERE o.event_id=$1 AND o.digest=$2 AND o.wake_hash=sqlc.arg(wake_hash)::bytea
    AND o.state='working' AND o.due_at>clock_timestamp() AND NOT o.recheck_resolved
FOR NO KEY UPDATE OF c,o;

-- name: SetHoldNativeVersion :execrows
-- The hold is written against the native order's version as it is now. A version
-- set earlier is replaced when the order has moved since: Jobs writes only at the
-- exact version, and its receipt keeps a hold already written from writing twice.
-- A first version is not given while another hold or a refund of the same
-- receipt is still on its way to the order.
UPDATE commerce.payment_outbox o SET hold_version=n.version
FROM commerce.payment_captures c JOIN commerce.orders n ON n.id=c.woo_order_id
WHERE o.event_id=$1 AND c.id=o.hold_receipt
    AND c.order_version IS NOT NULL AND NOT o.recheck_resolved AND o.hold_version IS DISTINCT FROM n.version
    AND (o.hold_version IS NOT NULL OR (
        NOT EXISTS (SELECT FROM commerce.payment_outbox a WHERE a.hold_receipt=o.hold_receipt AND a.hold_version IS NOT NULL AND NOT a.recheck_resolved)
        AND NOT EXISTS (SELECT FROM commerce.payment_refunds r WHERE r.receipt_id=o.hold_receipt AND r.expected_version IS NOT NULL AND r.state='confirmed')));

-- name: AttestHoldVersion :execrows
-- Jobs' witness of the written hold moves the receipt to the order version it saw; never backwards.
UPDATE commerce.payment_captures SET order_version=greatest(order_version,sqlc.arg(observed_version)::bigint),woo_hold_reasons=sqlc.arg(reasons)::text[]
WHERE id=$1 AND order_version IS NOT NULL AND woo_order_id=sqlc.arg(order_id)::bigint;

-- name: FinishHoldWake :execrows
UPDATE commerce.payment_outbox SET wake_hash=NULL,recheck_resolved=sqlc.arg(resolved)::boolean
WHERE event_id=$1 AND state='working' AND due_at>clock_timestamp() AND wake_hash=sqlc.arg(wake_hash)::bytea;

-- name: ExchangeHoldWriteWake :execrows
UPDATE commerce.payment_outbox SET wake_hash=sqlc.arg(next_hash)::bytea
WHERE event_id=$1 AND state='working' AND due_at>clock_timestamp() AND wake_hash=sqlc.arg(wake_hash)::bytea;

-- name: ReserveRefundVersion :exec
-- A confirmed refund is written against the native order's version as it is
-- now, and takes the current one again when the order has moved since. A first
-- version is not given while a hold of the same receipt is on its way to the order.
UPDATE commerce.payment_refunds r SET expected_version=n.version
FROM commerce.payment_captures c JOIN commerce.orders n ON n.id=c.woo_order_id
WHERE r.command_id=$1 AND c.id=r.receipt_id
    AND r.state='confirmed' AND c.order_version IS NOT NULL AND r.expected_version IS DISTINCT FROM n.version
    AND (r.expected_version IS NOT NULL OR NOT EXISTS (SELECT FROM commerce.payment_outbox a WHERE a.hold_receipt=c.id AND a.hold_version IS NOT NULL AND NOT a.recheck_resolved));
