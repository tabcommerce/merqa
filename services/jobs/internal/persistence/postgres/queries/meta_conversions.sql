-- name: ConsumeConversion :execrows
WITH interested AS (
 SELECT s.singleton FROM meta_conversion_settings s WHERE enabled AND (SELECT store_id FROM public.store_identity) = @expected_identity::uuid FOR SHARE
), receipt AS (
 INSERT INTO event_consumptions(event_id,consumer)
 SELECT sqlc.arg(event_id),'channels' FROM interested ON CONFLICT DO NOTHING RETURNING 1
)
INSERT INTO meta_conversion_deliveries(event_id,order_id,event_time,state,last_error)
SELECT sqlc.arg(event_id),sqlc.arg(order_id),sqlc.arg(event_time),
 CASE WHEN s.state='needs_token' THEN 'held' ELSE 'pending' END,
 CASE WHEN s.state='needs_token' THEN 'needs_token' ELSE '' END
FROM receipt r JOIN meta_conversion_settings s ON true ON CONFLICT DO NOTHING;

-- name: GetPurchaseDelivery :one
SELECT * FROM meta_conversion_deliveries WHERE order_id = @order_id AND (SELECT store_id FROM public.store_identity) = @expected_identity::uuid;

-- name: GetPurchaseSetting :one
SELECT * FROM meta_conversion_settings;

-- name: NativeMetaPurchase :one
SELECT jsonb_build_object(
 'marketing_consent',r.response->'marketing_consent',
 'event_source_url',r.response->'event_source_url','user_data',r.response->'user_data',
 'event_time',floor(extract(epoch FROM o.paid_at))::bigint,'currency',o.currency,'value',o.total_amount,
 'lines',(SELECT jsonb_agg(jsonb_build_object('product_id',l.product_id,'variation_id',l.variant_id,
 'quantity',l.quantity,'item_price',l.unit_price) ORDER BY l.id)
 FROM commerce.order_lines l WHERE l.order_id=o.id)
)::jsonb AS purchase
FROM commerce.orders o LEFT JOIN commerce.order_operation_receipts r
 ON r.order_id=o.id AND r.intent_key= @event_id
 AND r.action='order.conversion' AND r.status='completed'
WHERE o.id= @order_id;

-- name: UpdatePurchaseDelivery :execrows
UPDATE meta_conversion_deliveries SET state=sqlc.arg(new_state),last_error=sqlc.arg(reason),updated_at=sqlc.arg(at)
WHERE order_id=$1 AND (state='pending' OR
 (state='held' AND (sqlc.arg(new_state)::text='sent' OR sqlc.arg(reason)::text='too_old')));

-- name: BeginPurchaseAttempt :execrows
UPDATE meta_conversion_deliveries d SET attempts=attempts+1,updated_at=sqlc.arg(at)
WHERE order_id=sqlc.arg(order_id) AND d.state='pending'
 AND EXISTS(SELECT 1 FROM meta_conversion_settings s WHERE s.enabled AND s.state<>'needs_token' AND s.revision=sqlc.arg(revision));

-- name: HoldPurchaseToken :exec
WITH refused AS (
 UPDATE meta_conversion_settings s SET state='needs_token',last_error='invalid_token'
 WHERE s.revision=$1 RETURNING s.singleton
)
UPDATE meta_conversion_deliveries SET state='held',last_error='needs_token',updated_at=now()
WHERE EXISTS(SELECT FROM refused) AND state='pending';

-- name: PruneSentPurchases :execrows
DELETE FROM meta_conversion_deliveries WHERE (order_id) IN (
 SELECT d.order_id FROM meta_conversion_deliveries d WHERE d.state='sent' AND d.updated_at<sqlc.arg(before)
 ORDER BY d.updated_at LIMIT 1000);

-- name: OtherPendingPurchases :one
SELECT EXISTS(SELECT 1 FROM meta_conversion_deliveries WHERE state='pending' AND order_id<>$1);
