-- name: GetNotificationSettings :one
SELECT * FROM notification_settings;
-- name: GetNotificationTemplate :one
SELECT * FROM notification_templates WHERE key=$1;
-- name: ConsumeNotificationEvent :execrows
INSERT INTO event_consumptions(event_id,consumer) SELECT @event_id,'notifications' FROM public.store_identity WHERE store_id = @expected_identity::uuid ON CONFLICT DO NOTHING;
-- name: InsertNotificationDelivery :exec
INSERT INTO notification_deliveries(event_id,template,order_id,refund_id) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING;
-- How many of the store's emails are waiting to be sent, counting no further than lim: newest first, in the
-- order of notification_deliveries_recent, so a burst in progress is recognised after lim rows. Only the
-- last hour's rows are read, which bounds the work per event; older pending emails are not counted.
-- name: CountWaitingNotifications :one
SELECT count(*) FROM (SELECT 1 FROM notification_deliveries
 WHERE state='pending' AND created_at > now() - interval '1 hour'
 ORDER BY created_at DESC, event_id LIMIT sqlc.arg(lim)) waiting;
-- name: GetNotificationDelivery :one
SELECT * FROM notification_deliveries WHERE event_id = @event_id AND (SELECT store_id FROM public.store_identity) = @expected_identity::uuid;
-- name: StartNotificationDelivery :execrows
UPDATE notification_deliveries SET state='sending',provider=$2,failure_reason=$3,updated_at=now() WHERE event_id=$1 AND state='pending';
-- name: FailNotificationWithoutProvider :exec
-- A stale concurrent worker must not roll an in-flight or accepted send back to failed.
UPDATE notification_deliveries
SET state = 'failed', failure_reason = 'no_provider', last_failed_at = now(), updated_at = now()
WHERE event_id = $1 AND state = 'pending';
-- name: FinishNotificationDelivery :exec
UPDATE notification_deliveries SET state = @state, provider_id = @provider_id, updated_at = now(),
    last_failed_at=CASE WHEN @state='failed' THEN now() ELSE last_failed_at END,
    accepted_at=CASE WHEN @state='accepted' THEN now() ELSE accepted_at END
WHERE event_id=$1;
-- name: EventDestination :one
-- Events go to the store's one platform domain; shopper links use its primary domain. The store
-- is published (woo-takeover.md) when it is serving (nothing pauses it) and, in the SaaS edition,
-- its primary is a custom domain.
SELECT p.host AS platform, COALESCE(m.host, p.host)::text AS primary_host,
 COALESCE(m.kind = 'custom', false)::boolean AS primary_custom,
 (NOT s.edge_paused AND NOT s.billing_paused AND s.suspended_at IS NULL)::boolean AS serving
FROM domains p JOIN stores s ON s.singleton LEFT JOIN domains m ON m.is_primary
WHERE p.kind = 'platform';
-- name: NotificationStoreExists :one
SELECT EXISTS(SELECT 1 FROM public.store_identity WHERE store_id=$1);
-- name: ExhaustNotification :exec
UPDATE notification_deliveries SET state=CASE WHEN state='sending' THEN 'unknown' ELSE 'failed' END,updated_at=now(),
    last_failed_at=CASE WHEN state='pending' THEN now() ELSE last_failed_at END WHERE event_id=$1 AND state IN ('pending','sending');
-- name: NotificationProcessedAny :one
SELECT EXISTS (SELECT 1 FROM event_consumptions WHERE consumer = 'notifications' AND event_id = ANY(sqlc.arg(event_ids)::uuid[]))::boolean;

-- name: ReadOrderEmailState :one
-- One snapshot: a default text replacement and the neutralization of the live
-- row must always be observed together, including on acknowledgement retries.
SELECT COALESCE(t.revision,0)::bigint AS revision, COALESCE(t.enabled,true)::boolean AS enabled,
       COALESCE(t.subject,'')::text AS subject, COALESCE(t.html,'')::text AS html,
       (m.singleton IS NOT NULL)::boolean AS has_markets,
       COALESCE(jsonb_path_query_first(m.markets, '$[*] ? (@.primary == true)')->'languages'->>0,'')::text AS default_locale,
       COALESCE((SELECT jsonb_object_agg(x.language, jsonb_build_object('key', x.key, 'subject', x.subject, 'html', x.html))
                 FROM notification_template_texts x WHERE x.key = @key),'{}'::jsonb)::jsonb AS texts
FROM (SELECT 1) seed
LEFT JOIN notification_templates t ON t.key= @key
LEFT JOIN store_markets m ON true;

-- name: NativeNotificationOrder :one
SELECT coalesce(o.locale,'')::text AS locale, coalesce(o.market_id,'')::text AS market_id, coalesce(o.billing_address->>'email',c.email,'')::text AS email,
 coalesce((SELECT u.email FROM memberships m JOIN users u ON u.id=m.user_id WHERE m.role='owner' AND m.suspended_at IS NULL ORDER BY m.created_at,m.user_id LIMIT 1),'')::text AS owner_email,
 jsonb_build_object('shop',jsonb_build_object('name',s.name,'url','https://'||d.host),
 'customer',jsonb_build_object('name',concat_ws(' ',o.billing_address->>'first_name',o.billing_address->>'last_name'),'first_name',o.billing_address->>'first_name','email',o.billing_address->>'email'),
 'order',jsonb_build_object('id',o.id::text,'number',coalesce(nullif(o.number,''),o.id::text),'currency',o.currency,
 'billing_address',o.billing_address,'shipping_address',o.shipping_address,'payment_method',o.payment_method_title,
 'total_formatted',round(o.total_amount,o.price_decimals)::text,'subtotal_formatted',round(o.subtotal_amount+CASE WHEN o.prices_include_tax THEN coalesce((SELECT sum(subtotal_tax) FROM commerce.order_lines WHERE order_id=o.id),0) ELSE 0 END,o.price_decimals)::text,
 'tax_formatted',round(nullif(o.tax_total,0),o.price_decimals)::text,'tax_included',coalesce(o.prices_include_tax,false),
 'shipping_formatted',round(nullif(o.shipping_total+CASE WHEN o.prices_include_tax THEN coalesce(o.shipping_tax,0) ELSE 0 END,0),o.price_decimals)::text,
 'discount_formatted',round(nullif(o.discount_total+CASE WHEN o.prices_include_tax THEN coalesce(o.discount_tax,0) ELSE 0 END,0),o.price_decimals)::text,
 'refunded_formatted',round(nullif(o.refunded_total,0),o.price_decimals)::text,
 'items',coalesce((SELECT jsonb_agg(jsonb_build_object('product_id',l.product_id,'variant_id',l.variant_id,'name',l.title,'variant',l.variant_title,'image_url',l.image_url,'quantity',l.quantity,
 'total_formatted',round(l.total_net+CASE WHEN o.prices_include_tax THEN coalesce(l.total_tax,0) ELSE 0 END,o.price_decimals)::text) ORDER BY l.id)
 FROM commerce.order_lines l WHERE l.order_id=o.id),'[]')))::jsonb AS vars
FROM commerce.orders o JOIN stores s ON s.singleton
LEFT JOIN commerce.customers c ON c.id=o.customer_id
LEFT JOIN domains d ON d.is_primary
WHERE o.id = @order_id;

-- name: SetNativeNotificationState :execrows
UPDATE notification_deliveries SET state=sqlc.arg(state),failure_reason=sqlc.arg(reason),provider_id=sqlc.arg(provider_id),
 updated_at=now(),last_failed_at=CASE WHEN sqlc.arg(state)='failed' THEN now() ELSE last_failed_at END,
 accepted_at=CASE WHEN sqlc.arg(state)='accepted' THEN now() ELSE accepted_at END
WHERE event_id = @event_id AND state=sqlc.arg(expected)::text;

-- name: WithdrawalMailContext :one
SELECT r.locale, ''::text AS market_id, (r.statement->>'email')::text AS email,
 coalesce((SELECT u.email FROM memberships m JOIN users u ON u.id=m.user_id WHERE m.role='owner' AND m.suspended_at IS NULL ORDER BY m.created_at,m.user_id LIMIT 1),'')::text AS owner_email,
 jsonb_build_object('shop',jsonb_build_object('name',s.name,'url','https://'||d.host),'withdrawal',r.statement || jsonb_build_object('received_at',r.received_at) ||
 CASE WHEN r.merchant_event= @event_id::uuid THEN jsonb_build_object('matched',r.matched) ELSE '{}'::jsonb END)::jsonb AS vars
FROM commerce.withdrawal_receipts r JOIN stores s ON s.singleton LEFT JOIN domains d ON d.is_primary
WHERE r.customer_event= @event_id::uuid OR r.merchant_event= @event_id;

-- name: NativeNotificationRefund :one
-- Replaying a delayed event must not give the first refund the final one's wording.
SELECT round(r.amount,o.price_decimals)::text AS amount, round(history.total,o.price_decimals)::text AS cumulative,
       coalesce(history.total < o.total_amount,false)::boolean AS partial
FROM commerce.order_refunds r JOIN commerce.orders o ON o.id=r.order_id
CROSS JOIN LATERAL (
 SELECT sum(f.amount) AS total FROM commerce.order_refunds f
 WHERE f.order_id=r.order_id AND (f.created_at,f.id)<=(r.created_at,r.id)
) history
WHERE r.order_id = @order_id AND r.id = @refund_id;

-- name: NativeNotificationShipment :one
SELECT jsonb_build_object('carrier',f.tracking_company,'tracking_number',f.tracking_number,'tracking_url',f.tracking_url,
 'items',(SELECT jsonb_agg(jsonb_build_object('product_id',l.product_id,'variant_id',l.variant_id,'name',l.title,'quantity',i.quantity,'variant',l.variant_title,'image_url',l.image_url) ORDER BY l.id)
 FROM commerce.order_fulfillment_lines i JOIN commerce.order_lines l ON l.order_id=f.order_id AND l.id=i.line_id WHERE i.fulfillment_id=f.id),
 'partial', coalesce((SELECT sum(i.quantity) FROM commerce.order_fulfillment_lines i WHERE i.fulfillment_id=f.id),0)
 < (SELECT sum(greatest(quantity-coalesce(refunded_qty,0),0)) FROM commerce.order_line_sales WHERE order_id=f.order_id AND NOT coalesce(virtual,false)))::jsonb AS shipment
FROM commerce.order_fulfillments f WHERE f.order_id = @order_id AND f.id = @event_id AND f.status IS DISTINCT FROM 'reversed';

-- name: ManagedSender :one
SELECT s.name, coalesce(t.checkout_settings #>> '{general,contact_email}', '')::text AS contact,
 coalesce(t.checkout_settings -> 'mail_sender','{}')::jsonb AS profile,
 coalesce((t.checkout_settings #>> '{mail_sender,revision}')::bigint,0)::bigint AS revision
FROM stores s LEFT JOIN commerce.store_settings t ON t.singleton WHERE s.singleton;

-- name: DigitalDeliveryMail :one
SELECT o.order_key::text AS receipt,
 NOT EXISTS(SELECT FROM commerce.order_lines l WHERE l.order_id=o.id AND NOT coalesce(l.virtual,false)) AS digital_only,
 (SELECT jsonb_agg(jsonb_build_object('name',a.name,'bytes',a.bytes) ORDER BY a.name)
 FROM commerce.download_access a WHERE a.order_id=o.id AND a.available)::jsonb AS files
FROM commerce.orders o WHERE o.id=$1 AND coalesce(o.order_key,'')<>''
 AND EXISTS(SELECT FROM commerce.download_access a WHERE a.order_id=o.id AND a.available);

-- name: AcceptCustomerOrderMail :exec
-- Claim this transition and keep its private timeline copy atomically.
WITH sent AS (
 UPDATE notification_deliveries SET state='accepted',failure_reason='',provider_id= @provider_id,updated_at=now(),accepted_at=now()
 WHERE event_id= @event_id AND state='sending' AND NOT test
 RETURNING order_id,event_id
)
INSERT INTO commerce.order_notes(order_id,author_kind,author_name,customer_visible,body,event_key,email_meta,email_html)
SELECT s.order_id,'system','Notifications',false,'Customer email sent.', 'mail:'||s.event_id::text,@envelope::jsonb,@html::text
FROM sent s JOIN commerce.orders o ON o.id=s.order_id;
