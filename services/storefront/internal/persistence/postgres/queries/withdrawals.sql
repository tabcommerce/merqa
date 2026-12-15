-- name: LockWithdrawalIntake :exec
SELECT pg_advisory_xact_lock(hashtextextended('withdrawal-intake', 0));

-- name: PriorWithdrawal :one
SELECT intent, received_at FROM commerce.withdrawal_receipts WHERE request_key=$1;

-- name: RecordWithdrawal :one
WITH purchase AS (
 SELECT CASE WHEN count(*)=1 THEN min(o.id) END AS order_id FROM commerce.orders o
 WHERE lower(o.billing_address->>'email')=lower(@email::text)
 AND coalesce(nullif(o.number,''),o.id::text)= @reference::text AND o.order_state IS DISTINCT FROM 'checkout-draft'
)
INSERT INTO commerce.withdrawal_receipts(request_key,intent,statement,locale,market,order_id,matched,customer_event,merchant_event)
SELECT @request_key,@intent,@statement,@locale,@market,p.order_id,p.order_id IS NOT NULL,@customer_event,@merchant_event FROM purchase p
WHERE (SELECT count(*) FROM (SELECT id FROM commerce.withdrawal_receipts WHERE received_at>now()-interval '10 minutes' LIMIT 200) recent)<200
RETURNING id,received_at,order_id;
