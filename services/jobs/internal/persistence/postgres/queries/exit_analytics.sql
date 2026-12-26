-- name: ExitConsentCounts :many
SELECT  day, market, shown, accepted, rejected
FROM consent_daily
WHERE (sqlc.narg(after_day)::date IS NULL OR
       (day, market COLLATE "C") > (sqlc.narg(after_day)::date, sqlc.arg(after_market)::text COLLATE "C"))
ORDER BY day, market COLLATE "C"
LIMIT 256;

-- name: ExitUndeliveredCounts :many
SELECT  day, sessions
FROM session_drops
WHERE (sqlc.narg(after_day)::date IS NULL OR day > sqlc.narg(after_day)::date)
ORDER BY day
LIMIT 256;

-- name: ExitSessionBuckets :many
SELECT  bucket_start, channel, source, landing, device, country, sessions, cart_sessions, checkout_sessions, converted_sessions
FROM commerce.analytics_session_buckets
WHERE (sqlc.narg(after_bucket)::timestamptz IS NULL OR
       (bucket_start, channel COLLATE "C", source COLLATE "C", landing COLLATE "C", device COLLATE "C", country COLLATE "C") > (sqlc.narg(after_bucket)::timestamptz, sqlc.arg(after_channel)::text COLLATE "C", sqlc.arg(after_source)::text COLLATE "C", sqlc.arg(after_landing)::text COLLATE "C", sqlc.arg(after_device)::text COLLATE "C", sqlc.arg(after_country)::text COLLATE "C"))
ORDER BY bucket_start, channel COLLATE "C", source COLLATE "C", landing COLLATE "C", device COLLATE "C", country COLLATE "C"
LIMIT 256;
