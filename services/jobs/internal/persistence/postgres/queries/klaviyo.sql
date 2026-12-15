-- name: KlaviyoOrderCustomer :one
SELECT coalesce(customer_id,0)::bigint AS customer,coalesce(number,'')::text AS number,
 coalesce(total_amount::text,'')::text AS total,coalesce(currency,'')::text AS currency
FROM commerce.orders o WHERE o.id=sqlc.arg(order_id)
AND (o.checkout_id IS NULL OR EXISTS (SELECT 1 FROM commerce.checkout_marketing_facts f WHERE f.event_id=sqlc.arg(event_id) AND f.resource_id=o.id::text));

-- name: KlaviyoRecipient :one
SELECT c.email::text FROM commerce.customers c WHERE c.id=$1 AND (c.accepts_marketing OR EXISTS(SELECT 1 FROM marketing_subscriptions m WHERE m.customer_id=c.id AND m.email=lower(btrim(c.email)) AND m.confirmed_at IS NOT NULL)) AND c.email IS NOT NULL AND c.email<>'' AND EXISTS(SELECT 1 FROM klaviyo_settings WHERE enabled) FOR SHARE OF c;

-- name: ReadLockKlaviyoSettings :exec
SELECT pg_advisory_xact_lock_shared(hashtextextended('klaviyo_settings',0));

-- name: EnqueueKlaviyo :execrows
INSERT INTO klaviyo_deliveries(event_id,customer_id,kind,payload,subscription_id) VALUES ($1,NULLIF(sqlc.arg(customer)::bigint,0),$2,$3,NULLIF(sqlc.arg(subscription)::bigint,0)) ON CONFLICT(event_id) DO NOTHING;

-- name: ClaimKlaviyo :one
WITH due AS (SELECT d0.event_id FROM klaviyo_deliveries d0 WHERE d0.event_id=$1 AND status IN ('pending','retrying') AND next_attempt_at<=now() ORDER BY next_attempt_at,event_id LIMIT 1 FOR UPDATE SKIP LOCKED)
UPDATE klaviyo_deliveries d SET updated_at=now(),attempts=attempts+1,next_attempt_at=now()+ interval '60 seconds',status='retrying'
FROM due,klaviyo_settings s WHERE d.event_id=due.event_id AND s.enabled
RETURNING d.event_id,d.kind,d.payload,d.attempts,s.sealed_api_key;

-- name: FinishKlaviyo :exec
UPDATE klaviyo_deliveries SET updated_at=now(),status=$3,last_error=nullif(sqlc.arg(reason)::text,''),next_attempt_at=$4,
 finished_at=CASE WHEN $3 IN ('dead','delivered') THEN now() END
WHERE event_id=$1 AND attempts=$2 AND status='retrying';

-- name: PruneKlaviyo :execrows
DELETE FROM klaviyo_deliveries WHERE event_id IN (SELECT event_id FROM klaviyo_deliveries WHERE finished_at < now()-interval '30 days' ORDER BY finished_at LIMIT 1000);

-- name: ExitKlaviyoSettings :many
SELECT account_name,sealed_api_key,coalesce(list_id,'')::text AS list,enabled,verified_at FROM klaviyo_settings;

-- name: KlaviyoDueAt :one
SELECT next_attempt_at FROM klaviyo_deliveries WHERE event_id=$1 AND status IN ('pending','retrying');

-- name: KlaviyoSubscriber :one
SELECT m.email,coalesce(m.customer_id,0)::bigint AS customer FROM marketing_subscriptions m
WHERE m.id=$1 AND m.confirmed_at IS NOT NULL AND EXISTS(SELECT 1 FROM klaviyo_settings WHERE enabled) FOR SHARE OF m;

-- name: ExportMarketingSubscriptions :many
SELECT id,email,confirmed_at::timestamptz AS confirmed,unsubscribe_digest FROM marketing_subscriptions
WHERE confirmed_at IS NOT NULL AND id>sqlc.arg(after_id) ORDER BY id LIMIT 256;
