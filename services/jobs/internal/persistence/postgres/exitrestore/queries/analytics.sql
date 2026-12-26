-- name: RestoreExitConsentCounts :exec
INSERT INTO consent_daily (day, market, shown, accepted, rejected)
SELECT v.day, v.market, v.shown, v.accepted, v.rejected
FROM jsonb_to_recordset(sqlc.arg(entries)::jsonb) AS v(day date, market text, shown bigint, accepted bigint, rejected bigint);

-- name: RestoreExitUndeliveredCounts :exec
INSERT INTO session_drops (day, sessions)
SELECT v.day, v.sessions
FROM jsonb_to_recordset(sqlc.arg(entries)::jsonb) AS v(day date, sessions bigint);

-- name: RestoreExitSessionBuckets :exec
INSERT INTO commerce.analytics_session_buckets (bucket_start, channel, source, landing, device, country, sessions, cart_sessions, checkout_sessions, converted_sessions)
SELECT v.bucket_start, v.channel, coalesce(v.source,''), coalesce(v.landing,''), coalesce(v.device,''), coalesce(v.country,''),
       v.sessions, v.cart_sessions, v.checkout_sessions, v.converted_sessions
FROM jsonb_to_recordset(sqlc.arg(entries)::jsonb) AS v(bucket_start timestamptz, channel text, source text, landing text, device text, country text, sessions bigint, cart_sessions bigint, checkout_sessions bigint, converted_sessions bigint);
