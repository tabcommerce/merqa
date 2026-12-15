-- name: GetLabelCredential :one
SELECT sealed_credentials, settings,verified_at FROM shipping_provider_connections WHERE provider=$1;

-- name: SaveLabelOutcome :execrows
UPDATE commerce.shipping_labels SET status=sqlc.arg(next_status), provider_shipment_id=nullif(sqlc.arg(shipment_id)::text,''),
 tracking_number=nullif(sqlc.arg(tracking)::text,''), failure=nullif(sqlc.arg(reason)::text,''), receipt=sqlc.arg(details), updated_at=clock_timestamp()
 WHERE id=sqlc.arg(id) AND status=sqlc.arg(previous_status) AND updated_at=sqlc.arg(revision);

-- name: GetShippingLabel :one
SELECT * FROM commerce.shipping_labels WHERE id=$1;

-- name: ExportShippingLabels :many
SELECT id,to_jsonb(l) AS data FROM commerce.shipping_labels l WHERE id>$1 ORDER BY id LIMIT 256;

-- name: ExportLabelConnections :many
SELECT to_jsonb(c) AS data FROM shipping_provider_connections c ORDER BY provider;

-- name: UnresolvedLabelIDs :many
SELECT id FROM commerce.shipping_labels WHERE status IN ('requested','void_requested') AND id>$1 ORDER BY id LIMIT 256;
