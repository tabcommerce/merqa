-- name: PublishDueCheckoutAbandonment :one
SELECT commerce.publish_checkout_abandonment()::boolean;

-- name: CheckoutMarketingFact :one
SELECT topic,occurred_at,resource_id::text AS resource_id,refund_id::text AS refund_id FROM commerce.checkout_marketing_facts
WHERE event_id = @event_id;

-- name: LockAbandonedProviderOrders :many
SELECT o.id FROM commerce.orders o WHERE o.source='storefront' AND o.checkout_id IS NOT NULL AND o.payment_method IN ('merqa_stripe','merqa_paypal')
 AND NOT (o.business_purchase ? 'deposit_amount')
 AND o.order_state='pending' AND o.funds_state='unpaid' AND o.stock_state='none'
 AND NOT EXISTS (SELECT FROM commerce.checkout_attempts a WHERE a.checkout_id=o.checkout_id::text)
 AND o.created_at <= now()-interval '1 hour'
 ORDER BY o.created_at,o.id LIMIT 64 FOR UPDATE OF o SKIP LOCKED;

-- name: CancelUnattemptedProviderOrders :many
-- A fresh snapshot under the order lock sees an attempt that committed
-- between candidate selection and locking. bind_native_checkout takes FOR SHARE.
UPDATE commerce.orders o SET order_state='cancelled',cancelled_at=now(),updated_at=now(),version=version+1
WHERE o.id=ANY(@order_ids::bigint[]) AND o.created_at <= now()-interval '1 hour'
 AND o.source='storefront' AND o.checkout_id IS NOT NULL AND o.payment_method IN ('merqa_stripe','merqa_paypal')
 AND NOT (o.business_purchase ? 'deposit_amount')
 AND o.order_state='pending' AND o.funds_state='unpaid' AND o.stock_state='none'
 AND NOT EXISTS (SELECT FROM commerce.checkout_attempts a WHERE a.checkout_id=o.checkout_id::text) RETURNING o.id;
