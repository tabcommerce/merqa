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
SELECT  bucket_start, channel, sessions, cart_sessions, checkout_sessions
FROM commerce.analytics_session_buckets
WHERE (sqlc.narg(after_bucket)::timestamptz IS NULL OR
       (bucket_start, channel COLLATE "C") > (sqlc.narg(after_bucket)::timestamptz, sqlc.arg(after_channel)::text COLLATE "C"))
ORDER BY bucket_start, channel COLLATE "C"
LIMIT 256;
