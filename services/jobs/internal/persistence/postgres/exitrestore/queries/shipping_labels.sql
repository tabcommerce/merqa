-- name: RestoreShippingLabels :exec
INSERT INTO commerce.shipping_labels (id, order_id, fulfillment_id, provider, idempotency_key, attempt, provider_shipment_id, status, carrier, service, tracking_number, amount_minor, currency, failure, receipt, created_at, updated_at)
 SELECT r.id, r.order_id, r.fulfillment_id, r.provider, r.idempotency_key, r.attempt, r.provider_shipment_id, r.status, r.carrier, r.service, r.tracking_number, r.amount_minor, r.currency, r.failure, r.receipt, r.created_at, r.updated_at
 FROM jsonb_populate_recordset(NULL::commerce.shipping_labels,$1::jsonb) AS r;
-- name: ReseedShippingLabels :exec
SELECT setval('commerce.shipping_labels_id_seq',max(id),true) FROM commerce.shipping_labels HAVING max(id) IS NOT NULL;
-- name: RestoreLabelConnections :exec
INSERT INTO shipping_provider_connections (provider, sealed_credentials, sealing_key_id, verified_at, settings)
 SELECT r.provider, r.sealed_credentials, r.sealing_key_id, r.verified_at, r.settings
 FROM jsonb_populate_recordset(NULL::shipping_provider_connections,$1::jsonb) AS r;
