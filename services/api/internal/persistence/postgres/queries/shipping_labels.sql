-- name: GetLabelCredential :one
SELECT sealed_credentials, settings,verified_at FROM shipping_provider_connections WHERE provider=$1;

-- name: SaveLabelOutcome :execrows
UPDATE commerce.shipping_labels SET status=sqlc.arg(next_status), provider_shipment_id=nullif(sqlc.arg(shipment_id)::text,''),
 tracking_number=nullif(sqlc.arg(tracking)::text,''), failure=nullif(sqlc.arg(reason)::text,''), receipt=sqlc.arg(details), updated_at=clock_timestamp()
 WHERE id=sqlc.arg(id) AND status=sqlc.arg(previous_status) AND updated_at=sqlc.arg(revision);

-- name: ConnectLabelProvider :execrows
INSERT INTO shipping_provider_connections(provider,sealed_credentials,sealing_key_id,verified_at,settings)
VALUES ($1,$2,$3,clock_timestamp(),$4)
ON CONFLICT(provider) DO UPDATE SET sealed_credentials=excluded.sealed_credentials,sealing_key_id=excluded.sealing_key_id,
 verified_at=excluded.verified_at,settings=excluded.settings
WHERE NOT EXISTS (SELECT 1 FROM commerce.shipping_labels WHERE provider=excluded.provider AND status IN ('requested','void_requested'));

-- name: ListLabelConnections :many
SELECT provider,verified_at,settings FROM shipping_provider_connections ORDER BY provider;

-- name: LabelShipmentFacts :one
SELECT o.shipping_address,o.pickup_point, o.billing_address, o.version, coalesce((SELECT name FROM public.stores),'')::text AS sender_name,
 coalesce(s.base_address,'')::text AS street,coalesce(s.base_city,'')::text AS city,coalesce(s.base_postcode,'')::text AS zip,
 coalesce(s.base_country,'')::text AS country,coalesce(s.base_state,'')::text AS state
FROM commerce.orders o CROSS JOIN commerce.store_settings s
WHERE o.id=$1 AND o.cancelled_at IS NULL AND cardinality(coalesce(o.fulfillment_holds,'{}'))=0
 AND NOT EXISTS (SELECT FROM commerce.disputed_orders d WHERE d.order_id=o.id);

-- name: ClaimLabelPurchase :one
INSERT INTO commerce.shipping_labels(order_id,fulfillment_id,provider,idempotency_key,attempt,status,carrier,service,amount_minor,currency,receipt)
SELECT o.id,sqlc.narg(fulfillment_id)::uuid,sqlc.arg(provider),sqlc.arg(idempotency_key),sqlc.arg(attempt),'requested',sqlc.arg(carrier),sqlc.arg(service),
sqlc.arg(amount_minor)::bigint,sqlc.arg(currency)::text,sqlc.arg(receipt)::jsonb
FROM commerce.orders o JOIN shipping_provider_connections c ON c.provider=sqlc.arg(provider)
WHERE o.id=sqlc.arg(order_id) AND (sqlc.narg(fulfillment_id)::uuid IS NULL OR EXISTS (SELECT 1 FROM commerce.order_fulfillments f WHERE f.order_id=o.id AND f.id=sqlc.narg(fulfillment_id) AND f.status IS DISTINCT FROM 'reversed')) AND o.version=sqlc.arg(order_version) AND c.verified_at=sqlc.arg(connection_version)
 AND cardinality(coalesce(o.fulfillment_holds,'{}'))=0 AND NOT EXISTS (SELECT FROM commerce.disputed_orders d WHERE d.order_id=o.id)
ON CONFLICT DO NOTHING RETURNING *;

-- name: ClaimLabelVoid :one
UPDATE commerce.shipping_labels SET status='void_requested', updated_at=clock_timestamp() WHERE id=$1 AND status='purchased'
RETURNING *;

-- name: ReadOrderLabel :one
SELECT * FROM commerce.shipping_labels WHERE id=$1;

-- name: ReadPurchaseAttempt :one
SELECT * FROM commerce.shipping_labels WHERE idempotency_key=$1;

-- name: ListOrderLabels :many
SELECT * FROM commerce.shipping_labels WHERE order_id=$1 ORDER BY id DESC;

-- name: LockLabelProvider :exec
SELECT pg_advisory_xact_lock(hashtextextended('shipping_label_provider:' || sqlc.arg(provider)::text,0));

-- name: LabelFulfillments :many
SELECT id FROM commerce.order_fulfillments WHERE order_id=$1 AND status IS DISTINCT FROM 'reversed';

-- name: NextLabelAttempt :one
SELECT coalesce(max(attempt),0)::integer+1 AS attempt FROM commerce.shipping_labels WHERE order_id=$1 AND fulfillment_id IS NOT DISTINCT FROM sqlc.narg(fulfillment_id)::uuid;

-- name: DisconnectLabelProvider :execrows
DELETE FROM shipping_provider_connections c WHERE c.provider=$1 AND NOT EXISTS (SELECT 1 FROM commerce.shipping_labels l WHERE l.provider=c.provider AND status IN ('requested','void_requested'));

-- name: LabelCustomsLines :one
SELECT CASE WHEN sqlc.narg(fulfillment)::uuid IS NULL THEN
 (SELECT coalesce(jsonb_agg(jsonb_build_object('line_id',u.id,'quantity',u.pending) ORDER BY u.id),'[]')
  FROM (
    SELECT l.id, l.quantity - greatest(sent.qty,received.qty) - greatest(credited.unsent,l.refunded_qty-credited.sent-received.qty) AS pending
    FROM commerce.order_line_sales l
    CROSS JOIN LATERAL (SELECT coalesce(sum(p.refund_unshipped),0) AS unsent,coalesce(sum(p.refund_shipped),0) AS sent
                       FROM commerce.order_fulfillment_plans p WHERE p.order_id=l.order_id AND p.line_id=l.id) credited
    CROSS JOIN LATERAL (SELECT coalesce(sum(f.quantity),0) AS qty FROM commerce.order_fulfillment_lines f
                       JOIN commerce.order_fulfillments h ON (h.order_id,h.id)=(f.order_id,f.fulfillment_id)
                       WHERE f.order_id=l.order_id AND f.line_id=l.id AND h.status IS DISTINCT FROM 'reversed') sent
    CROSS JOIN LATERAL (SELECT coalesce(sum(r.received_qty),0) AS qty FROM commerce.order_return_lines r
                       WHERE r.order_id=l.order_id AND r.line_id=l.id) received
    WHERE l.order_id=sqlc.arg(order_id) AND NOT coalesce(l.virtual,false)
  ) u WHERE u.pending>0)
 ELSE (SELECT commerce.shipment_items(f.id) FROM commerce.order_fulfillments f WHERE f.order_id=sqlc.arg(order_id) AND id=sqlc.narg(fulfillment) AND f.status IS DISTINCT FROM 'reversed') END::jsonb AS items;

-- name: ReadLabelClientKey :one
SELECT * FROM commerce.shipping_labels WHERE order_id=$1 AND receipt ? 'client_key' AND receipt->>'client_key'=sqlc.arg(client_key)::text;
