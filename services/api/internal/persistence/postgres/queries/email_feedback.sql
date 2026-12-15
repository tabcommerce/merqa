-- Bounces and complaints (notifications.md "Bounces and complaints").

-- name: GetEmailFeedbackSettings :one
SELECT sealed_secret, last_event_at FROM public.email_feedback_settings WHERE singleton;

-- name: SaveEmailFeedbackSecret :exec
INSERT INTO public.email_feedback_settings AS s (singleton, sealed_secret) VALUES (true, sqlc.arg(sealed_secret)::bytea)
ON CONFLICT (singleton) DO UPDATE SET sealed_secret = excluded.sealed_secret, updated_at = now();

-- name: DeleteEmailFeedbackSettings :exec
DELETE FROM public.email_feedback_settings WHERE singleton;

-- name: TouchEmailFeedback :exec
UPDATE public.email_feedback_settings SET last_event_at = now() WHERE singleton;

-- name: UpsertEmailSuppressions :exec
-- A permanent bounce outranks a complaint: once either reported one, the address stays bounced.
INSERT INTO public.email_suppressions AS s (address, reason, provider, provider_event_id, detail)
SELECT DISTINCT a.address, sqlc.arg(reason)::text, 'resend', sqlc.arg(provider_event_id)::text, sqlc.arg(detail)::text
FROM unnest(sqlc.arg(addresses)::text[]) AS a(address)
ON CONFLICT (address) DO UPDATE SET
  reason = CASE WHEN s.reason = 'bounced' OR excluded.reason = 'bounced' THEN 'bounced' ELSE 'complained' END,
  provider_event_id = excluded.provider_event_id,
  detail = CASE WHEN excluded.reason = 'bounced' OR s.reason <> 'bounced' THEN excluded.detail ELSE s.detail END,
  updated_at = now();

-- name: MarkDeliveryFeedback :execrows
UPDATE public.notification_deliveries
SET feedback = CASE WHEN feedback = 'bounced' THEN 'bounced' ELSE sqlc.arg(feedback)::text END, updated_at = now()
WHERE provider = 'resend' AND provider_id <> '' AND provider_id = sqlc.arg(provider_id)::text;

-- name: ListEmailSuppressions :many
SELECT address, reason, detail, created_at, updated_at FROM public.email_suppressions
WHERE (sqlc.arg(search)::text = '' OR strpos(address, lower(sqlc.arg(search)::text)) > 0)
ORDER BY updated_at DESC, address LIMIT 200;

-- name: CountEmailSuppressions :one
-- The same filter as ListEmailSuppressions: the total is the number of matching addresses.
SELECT count(*)::bigint FROM public.email_suppressions
WHERE (sqlc.arg(search)::text = '' OR strpos(address, lower(sqlc.arg(search)::text)) > 0);

-- name: DeleteEmailSuppression :execrows
DELETE FROM public.email_suppressions WHERE address = sqlc.arg(address)::text;
