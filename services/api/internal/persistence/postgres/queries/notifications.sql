-- name: GetNotificationSettings :one
SELECT * FROM notification_settings;
-- name: SaveNotificationSettings :one
INSERT INTO notification_settings(sealed_config)
SELECT @sealed_config WHERE @expected_revision::bigint=0 OR EXISTS(SELECT 1 FROM notification_settings)
ON CONFLICT(singleton) DO UPDATE SET sealed_config=excluded.sealed_config,revision=notification_settings.revision+1
WHERE notification_settings.revision= @expected_revision
RETURNING *;
-- name: ListNotificationTemplates :many
SELECT * FROM notification_templates  ORDER BY key;
-- name: ListLegacyEditorTemplates :many
-- Resolve the primary locale to the same base language as BaseLanguage. A
-- missing markets document has no editable default-language row.
WITH store_default AS (
    SELECT COALESCE(substring(lower(jsonb_path_query_first(m.markets,
        '$[*] ? (@.primary == true)')->'languages'->>0) FROM '^([a-z]{2,3})(?:[-_]|$)'), 'en') AS language
    FROM store_markets m
)
SELECT sqlc.embed(t), COALESCE(x.language,'')::text AS text_language,
       COALESCE(x.subject,'')::text AS default_subject, COALESCE(x.html,'')::text AS default_html
FROM notification_templates t
LEFT JOIN notification_template_texts x
  ON x.key = t.key AND x.language = (SELECT language FROM store_default)
WHERE (@template_key::text = '' OR t.key = @template_key);
-- name: SaveNotificationTemplate :one
INSERT INTO notification_templates(key,enabled,subject,html)
SELECT @key,@enabled,@subject,@html WHERE @expected_revision::bigint=0 OR EXISTS(SELECT 1 FROM notification_templates WHERE key= @key)
ON CONFLICT(key) DO UPDATE SET enabled=excluded.enabled,subject=excluded.subject,html=excluded.html,revision=notification_templates.revision+1
WHERE notification_templates.revision= @expected_revision
RETURNING *;
-- name: ListNotificationDeliveries :many
-- What needs the merchant: sends that failed or whose result is unknown (notifications.md "Deliveries").
-- current_order_number is the number of the order a send is about, while the store still holds that order.
SELECT d.*,
       COALESCE((SELECT COALESCE(o.number, o.id::text) FROM commerce.orders o
                 WHERE o.id = d.order_id), '')::text AS current_order_number
FROM notification_deliveries d
WHERE NOT d.test AND d.state IN ('failed','unknown')
  AND (d.failure_reason NOT IN ('invoice_sending','resend_sending') OR d.created_at < now()-interval '5 minutes')
  AND (NOT @retryable_orders_only::boolean OR (d.state = 'failed' AND NOT starts_with(d.failure_reason,'invoice_') AND NOT starts_with(d.failure_reason,'resend_') AND d.template = ANY(@order_templates::text[])))
ORDER BY d.created_at DESC, d.event_id LIMIT 100;
-- name: ResolveNotificationDelivery :one
UPDATE notification_deliveries SET state= @state,failure_reason='',updated_at=now()
WHERE event_id= @event_id AND NOT test AND state IN ('failed','unknown')
-- A live manual send owns its delivery. An interrupted one can be
-- reconciled after the send deadline, but cannot be retried by Jobs.
AND (failure_reason NOT IN ('invoice_sending','resend_sending') OR created_at < now()-interval '5 minutes')
AND (@state::text <> 'pending' OR (state='failed' AND NOT starts_with(failure_reason,'invoice_') AND NOT starts_with(failure_reason,'resend_') AND NOT (template='customer_code' AND starts_with(failure_reason,'customer_code_')))) RETURNING *;
-- name: StartTestDelivery :exec
INSERT INTO notification_deliveries(event_id,template,state,provider,test,recipient,order_number)
VALUES(@event_id,@template,'sending',@provider,true,@recipient,@order_number);
-- name: FinishTestDelivery :exec
UPDATE notification_deliveries SET state= @state,provider_id= @provider_id,updated_at=now()
WHERE event_id= @event_id AND test AND state='sending';
-- name: VerifyNotificationProvider :exec
UPDATE notification_settings SET verified_revision=revision WHERE revision= @revision;

-- name: OrderEmailOutcomes :one
-- Seek each template's latest acceptance. The failure and attention indexes
-- restrict the other two counts to the requested window or unresolved rows.
SELECT
  (SELECT count(*) FROM notification_deliveries n
   WHERE NOT test AND template = ANY(@templates::text[])
     AND last_failed_at >= now() - interval '7 days') AS failed_last_7_days,
  (SELECT count(*) FROM notification_deliveries n
   WHERE NOT test AND template = ANY(@templates::text[])
     AND state = 'failed') AS awaiting_retry,
  (SELECT d.accepted_at FROM unnest(@templates::text[]) AS keys(key)
   CROSS JOIN LATERAL (
     SELECT accepted_at FROM notification_deliveries n
     WHERE NOT test AND template = keys.key AND accepted_at IS NOT NULL
     ORDER BY accepted_at DESC LIMIT 1
) d ORDER BY d.accepted_at DESC LIMIT 1) AS last_delivered_at;

-- name: ReadOrderEmailState :one
-- One snapshot: a default text replacement and the neutralization of the live
-- row must always be observed together, including on acknowledgement retries.
SELECT COALESCE(t.revision,0)::bigint AS revision, COALESCE(t.enabled,true)::boolean AS enabled,
       COALESCE(t.subject,'')::text AS subject, COALESCE(t.html,'')::text AS html,
       COALESCE((SELECT m.markets FROM store_markets m),'null'::jsonb)::jsonb AS markets,
       COALESCE((SELECT jsonb_object_agg(x.language, jsonb_build_object('key', x.key, 'subject', x.subject, 'html', x.html))
                 FROM notification_template_texts x WHERE x.key = @key),'{}'::jsonb)::jsonb AS texts
FROM (SELECT 1) seed
LEFT JOIN notification_templates t ON t.key= @key;

-- name: SaveNotificationLanguageText :exec
INSERT INTO notification_template_texts(key,language,subject,html)
VALUES(@key,@language,@subject,@html)
ON CONFLICT (key,language) DO UPDATE
SET subject=excluded.subject, html=excluded.html, updated_at=now();

-- name: DeleteNotificationLanguageText :exec
DELETE FROM notification_template_texts WHERE key= @key AND language= @language;

-- name: LockNotificationMarkets :exec
-- Keep the validated default and membership stable until the text write commits.
SELECT singleton FROM store_markets  FOR SHARE;

-- name: NotificationMailContext :one
-- What a preview or a test email is rendered with: the shop, and the variables of one order as Jobs renders
-- them for a delivery (its NativeNotificationOrder): amounts as plain decimals the caller prints in the order's
-- locale. The order is the one named, or the store's newest when use_latest is set; has_order says whether the
-- store holds it. market_* is the store's default market, which sample money is printed in.
SELECT (o.id IS NOT NULL)::boolean AS has_order,
       COALESCE(o.market_id, '')::text AS order_market, COALESCE(o.locale, '')::text AS order_locale,
       COALESCE(jsonb_path_query_first(mk.markets, '$[*] ? (@.primary == true)')->>'currency', ss.currency, 'USD')::text AS market_currency,
       COALESCE((jsonb_path_query_first(mk.markets, '$[*] ? (@.primary == true)')->>'currency_decimals')::int, ss.price_decimals, 2)::int AS market_decimals,
       COALESCE(jsonb_path_query_first(mk.markets, '$[*] ? (@.primary == true)')->'languages'->>0, 'en')::text AS market_locale,
       (jsonb_build_object('shop', jsonb_build_object('name', s.name, 'url', 'https://' || d.host))
        || CASE WHEN o.id IS NULL THEN '{}'::jsonb ELSE jsonb_build_object(
          'customer', jsonb_build_object('name', concat_ws(' ', o.billing_address->>'first_name', o.billing_address->>'last_name'),
            'first_name', o.billing_address->>'first_name', 'email', o.billing_address->>'email'),
          'order', jsonb_build_object('id', o.id::text, 'number', coalesce(nullif(o.number,''),o.id::text), 'currency', o.currency, 'locale', COALESCE(o.locale, ''),
            'billing_address', o.billing_address, 'shipping_address', o.shipping_address, 'payment_method', o.payment_method_title,
            'total_formatted', round(o.total_amount, o.price_decimals)::text,
            'subtotal_formatted', round(o.subtotal_amount + CASE WHEN o.prices_include_tax
                THEN coalesce((SELECT sum(subtotal_tax) FROM commerce.order_lines WHERE order_id=o.id),0) ELSE 0 END, o.price_decimals)::text,
            'tax_formatted', round(nullif(o.tax_total,0), o.price_decimals)::text, 'tax_included', coalesce(o.prices_include_tax,false),
            'shipping_formatted', round(nullif(o.shipping_total + CASE WHEN o.prices_include_tax THEN coalesce(o.shipping_tax,0) ELSE 0 END,0), o.price_decimals)::text,
            'discount_formatted', round(nullif(o.discount_total + CASE WHEN o.prices_include_tax THEN coalesce(o.discount_tax,0) ELSE 0 END,0), o.price_decimals)::text,
            'refunded_formatted', round(nullif(o.refunded_total,0), o.price_decimals)::text,
            'items', COALESCE((SELECT jsonb_agg(jsonb_build_object('product_id', l.product_id, 'variant_id', l.variant_id, 'name', l.title, 'variant', l.variant_title, 'image_url', l.image_url,
                'quantity', l.quantity, 'total_formatted', round(l.total_net + CASE WHEN o.prices_include_tax THEN coalesce(l.total_tax,0) ELSE 0 END, o.price_decimals)::text) ORDER BY l.id)
              FROM commerce.order_lines l WHERE l.order_id = o.id), '[]'::jsonb))) END)::jsonb AS vars
FROM stores s
LEFT JOIN domains d ON d.is_primary
LEFT JOIN store_markets mk ON true
LEFT JOIN commerce.store_settings ss ON true
LEFT JOIN commerce.orders o ON o.id = CASE WHEN @use_latest::boolean
    THEN (SELECT n.id FROM commerce.orders n  ORDER BY n.created_at DESC, n.id DESC LIMIT 1)
    ELSE NULLIF(@order_id::bigint, 0) END
WHERE s.singleton;

-- name: ManagedSender :one
SELECT s.name, coalesce(t.checkout_settings #>> '{general,contact_email}', '')::text AS contact,
 coalesce(t.checkout_settings -> 'mail_sender','{}')::jsonb AS profile,
 coalesce((t.checkout_settings #>> '{mail_sender,revision}')::bigint,0)::bigint AS revision
FROM stores s LEFT JOIN commerce.store_settings t ON t.singleton WHERE s.singleton;

-- name: SaveManagedSender :execrows
INSERT INTO commerce.store_settings AS s (checkout_settings)
SELECT jsonb_build_object('mail_sender', @profile::jsonb) WHERE @revision::bigint=0 OR EXISTS (SELECT 1 FROM commerce.store_settings)
ON CONFLICT(singleton) DO UPDATE SET
 checkout_settings=jsonb_set(coalesce(s.checkout_settings,'{}'),'{mail_sender}',@profile::jsonb),
 version=s.version+1,updated_at=now()
WHERE coalesce((s.checkout_settings #>> '{mail_sender,revision}')::bigint,0) = sqlc.arg(revision)::bigint;
