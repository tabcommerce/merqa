-- name: ListDailyConsent :many
SELECT market, to_char(day, 'YYYY-MM-DD')::text AS day, shown, accepted, rejected
FROM consent_daily
WHERE day >= (now() AT TIME ZONE 'UTC')::date - 89
ORDER BY day DESC, market;
