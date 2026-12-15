-- name: RestoreKlaviyoSettings :exec
INSERT INTO klaviyo_settings (sealed_api_key,sealing_key_id,list_id,enabled,verified_at,account_name)
VALUES ($1,$2,nullif(sqlc.arg(list)::text,''),$3,$4,sqlc.arg(account_name));

-- name: RestoreMarketingSubscriptions :execrows
INSERT INTO marketing_subscriptions(id,email,customer_id,confirmed_at,requested_at,unsubscribe_digest)
SELECT m.id,m.email,(SELECT min(c.id) FROM commerce.customers c WHERE lower(btrim(c.email))=m.email),m.confirmed,m.confirmed,decode(m.digest,'hex')
FROM jsonb_to_recordset(sqlc.arg(batch)::jsonb) AS m(id bigint,email text,confirmed timestamptz,digest text);

-- name: AdvanceMarketingSubscriptionSequence :exec
SELECT setval(pg_get_serial_sequence('marketing_subscriptions','id'),coalesce(max(id),1),count(*)>0) FROM marketing_subscriptions;
