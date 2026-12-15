-- name: ArchiveSealedRows :many
SELECT 'payment'::text AS family, ctid::text AS row_id, sealed AS ciphertext FROM commerce.payment_grants WHERE sealed IS NOT NULL
UNION ALL SELECT 'notification',ctid::text,sealed_config FROM public.notification_settings WHERE sealed_config IS NOT NULL
UNION ALL SELECT 'webhook',ctid::text,config FROM public.application_installations WHERE config IS NOT NULL
UNION ALL SELECT 'review',ctid::text,admin_key FROM public.review_settings WHERE admin_key IS NOT NULL
UNION ALL SELECT 'klaviyo',ctid::text,sealed_api_key FROM public.klaviyo_settings WHERE sealed_api_key IS NOT NULL
UNION ALL SELECT 'shipping',ctid::text,sealed_credentials FROM public.shipping_provider_connections WHERE sealed_credentials IS NOT NULL
UNION ALL SELECT 'media',ctid::text,sealed_credentials FROM public.media_storage_settings WHERE sealed_credentials IS NOT NULL;

-- name: ApplyArchiveSealedRows :exec
WITH changes AS (
 SELECT value->>'family' AS family,(value->>'row_id')::tid AS tid,decode(value->>'ciphertext','base64') AS box,
        decode(value->>'storefront','base64') AS front, value->>'key_id' AS key_id
 FROM jsonb_array_elements(@changes::jsonb)
), payments AS (
 UPDATE commerce.payment_grants t SET sealed=p.box FROM changes p WHERE p.family='payment' AND t.ctid=p.tid
), notification AS (
 UPDATE public.notification_settings t SET sealed_config=p.box FROM changes p WHERE p.family='notification' AND t.ctid=p.tid
), webhooks AS (
 UPDATE public.application_installations t SET config=p.box FROM changes p WHERE p.family='webhook' AND t.ctid=p.tid
), reviews AS (
 UPDATE public.review_settings t SET admin_key=p.box,storefront_key=coalesce(p.front,t.storefront_key)
 FROM changes p WHERE p.family='review' AND t.ctid=p.tid
), marketing AS (
 UPDATE public.klaviyo_settings t SET sealed_api_key=p.box,sealing_key_id=p.key_id FROM changes p WHERE p.family='klaviyo' AND t.ctid=p.tid
), shipping AS (
 UPDATE public.shipping_provider_connections t SET sealed_credentials=p.box,sealing_key_id=p.key_id FROM changes p WHERE p.family='shipping' AND t.ctid=p.tid
)
UPDATE public.media_storage_settings t SET sealed_credentials=p.box,sealing_key_id=p.key_id FROM changes p WHERE p.family='media' AND t.ctid=p.tid;

-- name: PreviousArchiveStorage :one
SELECT previous FROM public.media_storage_settings WHERE previous IS NOT NULL;

-- name: ResealPreviousArchiveStorage :exec
UPDATE public.media_storage_settings SET previous=previous || jsonb_build_object('sealed_credentials',@box::text,'sealing_key_id',@key_id::text);
