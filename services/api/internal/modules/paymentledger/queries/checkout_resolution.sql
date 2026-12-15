-- name: LockCheckoutResolutionCapture :one
SELECT c.checkout_id,c.quote_revision,c.attempt_id,c.source,c.payment_reference,c.woo_order_id,c.order_version,c.woo_hold_reasons,
  jsonb_path_exists(c.disputes,'$.* ? (@ != "cleared")')::boolean AS disputed,
  EXISTS(SELECT FROM commerce.payment_refunds f WHERE f.receipt_id=c.id AND f.state<>'failed')::boolean AS refunded
FROM commerce.payment_captures c WHERE c.id = @receipt_id FOR NO KEY UPDATE;

-- name: GetCheckoutResolution :one
SELECT semantic_digest,state FROM commerce.checkout_commands
WHERE command_id = @command_id AND operation IN ('replenish','approve_discrepancy');

-- name: PendingCheckoutResolution :one
SELECT EXISTS(SELECT FROM commerce.checkout_commands WHERE original_receipt = @receipt_id AND state IN ('claimed','pending','uncertain'))::boolean;

-- name: CreateCheckoutResolution :execrows
INSERT INTO commerce.checkout_commands(checkout_id,quote_revision,attempt_id,command_id,semantic_digest,operation,expected_version,actor,actor_id,original_receipt,expected_order_version,expected_holds,reason)
VALUES(@checkout_id,@quote_revision,@attempt_id,@command_id,@digest,@operation,@expected_version,'merchant',@actor_id,@receipt_id,@native_version,@holds,@reason)
ON CONFLICT DO NOTHING;

-- name: LeaseCheckoutResolution :one
UPDATE commerce.checkout_commands SET state='claimed',native_claimed=false,native_permit_hash=NULL,lease_id = @lease_id,lease_until=clock_timestamp()+interval '30 seconds'
WHERE command_id = @command_id AND operation IN ('replenish','approve_discrepancy')
AND (state IN ('pending','uncertain') OR (state='claimed' AND lease_until<=clock_timestamp()))
RETURNING checkout_id,quote_revision,attempt_id,operation,expected_version,expected_order_version,expected_holds,actor_id,original_receipt,lease_until,reason;

-- name: DueCheckoutResolutions :many
-- Scan pending commands in bounded batches.
SELECT (SELECT store_id FROM public.store_identity)::uuid AS identity,command_id FROM commerce.checkout_commands WHERE operation IN ('replenish','approve_discrepancy')
AND (state='pending' OR state='uncertain' OR (state='claimed' AND lease_until<=clock_timestamp()))
AND command_id > @after_command::uuid
ORDER BY command_id LIMIT 8;
