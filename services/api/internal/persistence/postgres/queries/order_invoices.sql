-- name: AdminInvoiceCheckout :one
-- The pay page excludes the sample method and subscription purchases. Read
-- only grant availability here, never provider credentials.
SELECT coalesce((SELECT host FROM domains WHERE is_primary),'')::text AS host,
       EXISTS(SELECT FROM commerce.purchase_cycles WHERE order_id = sqlc.arg(order_id)::bigint) AS subscription,
       (commerce.checkout_public_tenders() @> '[{"provider":"stripe"}]')::boolean AS stripe,
       (EXISTS(SELECT FROM commerce.store_settings
               WHERE checkout_settings->'payments'->>'bacs.enabled'='yes'
                  OR checkout_settings->'payments'->>'cheque.enabled'='yes')
        OR EXISTS(SELECT FROM store_gateways
                  WHERE gateways @> '[{"id":"bacs","enabled":true}]'
                     OR gateways @> '[{"id":"cheque","enabled":true}]'))::boolean AS offline,
       ((EXISTS(SELECT FROM commerce.store_settings WHERE checkout_settings->'payments'->>'cod.enabled'='yes')
         OR EXISTS(SELECT FROM store_gateways WHERE gateways @> '[{"id":"cod","enabled":true}]'))
        AND EXISTS(SELECT FROM commerce.order_lines l WHERE l.order_id = sqlc.arg(order_id)
                   AND (NOT coalesce(l.virtual,false) OR NOT EXISTS(
                     SELECT FROM commerce.download_grants g WHERE g.line_id=l.id))))::boolean AS cod;

-- name: AdminOrderMailSuppressed :one
SELECT EXISTS(SELECT FROM email_suppressions WHERE reason='bounced' AND address=ANY(sqlc.arg(addresses)::text[]));

-- name: AdminClaimOrderMail :execrows
-- A process interruption leaves an ambiguous send. Replaying an operation
-- checks its receipt, never resends to a different recipient from Jobs.
INSERT INTO notification_deliveries(event_id,template,order_id,state,provider,failure_reason)
SELECT sqlc.arg(event_id)::uuid,sqlc.arg(template)::text,sqlc.arg(order_id)::bigint,'unknown',sqlc.arg(provider)::text,sqlc.arg(reason)::text
WHERE CASE WHEN sqlc.arg(provider)::text='managed' THEN
    coalesce((SELECT (checkout_settings #>> '{mail_sender,revision}')::bigint FROM commerce.store_settings),0) = sqlc.arg(revision)::bigint
  ELSE EXISTS(SELECT FROM notification_settings WHERE revision=sqlc.arg(revision)::bigint AND revision=verified_revision)
  END;

-- name: AdminFinishInvoice :execrows
UPDATE commerce.order_operation_receipts SET status= sqlc.arg(status)::text,response= sqlc.arg(response)::jsonb,updated_at=now()
WHERE intent_key = sqlc.arg(intent_key) AND order_id = sqlc.arg(order_id) AND action='order.operation'
  AND response->>'action'='invoice' AND status IN ('unknown','reviewed');

-- name: AdminOrderMailDelivery :execrows
UPDATE notification_deliveries
SET state= sqlc.arg(state)::text, provider_id= sqlc.arg(provider_id), failure_reason= sqlc.arg(reason)::text, updated_at=now(),
    accepted_at=CASE WHEN sqlc.arg(state)='accepted' THEN now() END,
    last_failed_at=CASE WHEN sqlc.arg(state)='failed' THEN now() END
WHERE event_id = sqlc.arg(event_id) AND state='unknown' AND failure_reason IN ('invoice_sending','resend_sending');

-- name: AdminOrderMailNote :exec
INSERT INTO commerce.order_notes(order_id,author_kind,author_name,customer_visible,body,event_key,email_meta,email_html)
VALUES(sqlc.arg(order_id),'system','Notifications',false,'Customer email sent.', 'mail:'|| sqlc.arg(event_id)::uuid::text,sqlc.arg(envelope)::jsonb,sqlc.arg(html)::text);

-- name: AdminFinishOrderResend :execrows
UPDATE commerce.order_operation_receipts SET status=sqlc.arg(status)::text,updated_at=now()
WHERE intent_key=sqlc.arg(intent_key) AND order_id=sqlc.arg(order_id)
  AND action='order.email_resend' AND status='unknown';
