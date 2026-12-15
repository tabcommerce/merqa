-- name: ClaimCustomerCodeDelivery :one
-- A claim remains unknown across process death. The only retry is a fresh
-- code: this delivery owns no persisted mail body, address or challenge.
WITH claim AS (
 INSERT INTO notification_deliveries(event_id,template,state,failure_reason)
 SELECT @event_id,'customer_code','unknown','customer_code_unconfirmed' FROM stores s WHERE s.singleton
 ON CONFLICT(event_id) DO NOTHING RETURNING 1
)
SELECT s.name FROM stores s JOIN claim c ON true;

-- name: FinishCustomerCodeDelivery :exec
UPDATE notification_deliveries SET state = @state, provider = @provider, failure_reason = @reason,
 provider_id = @provider_id,updated_at=now(),accepted_at=CASE WHEN @state='accepted' THEN now() END,
 last_failed_at=CASE WHEN @state IN ('failed','unknown') THEN now() END
WHERE event_id = @event_id AND template='customer_code' AND state='unknown' AND failure_reason='customer_code_unconfirmed';
