-- name: AddSessionCounts :exec
-- One flush of a Storefront instance: additive upsert into the open rows
-- (packages/contracts/analytics.md). Claimed rows are outside the partial
-- index, so counts for a claimed key start a new open row. ORDER BY gives concurrent flushes the same lock order.
INSERT INTO session_buffer (bucket_start, channel, source, landing, device, country, sessions, cart_sessions, checkout_sessions)
SELECT u.bucket_start, u.channel, u.source, u.landing, u.device, u.country, u.sessions, u.cart_sessions, u.checkout_sessions
FROM (
  SELECT unnest(@bucket_starts::timestamptz[]) AS bucket_start,
    unnest(@channels::text[]) AS channel, unnest(@sources::text[]) AS source, unnest(@landings::text[]) AS landing,
    unnest(@devices::text[]) AS device, unnest(@countries::text[]) AS country, unnest(@sessions::bigint[]) AS sessions,
    unnest(@cart_sessions::bigint[]) AS cart_sessions, unnest(@checkout_sessions::bigint[]) AS checkout_sessions
) AS u
ORDER BY u.bucket_start, u.channel, u.source, u.landing, u.device, u.country
ON CONFLICT (bucket_start, channel, source, landing, device, country) WHERE batch_id IS NULL
DO UPDATE SET sessions = session_buffer.sessions + EXCLUDED.sessions,
  cart_sessions = session_buffer.cart_sessions + EXCLUDED.cart_sessions,
  checkout_sessions = session_buffer.checkout_sessions + EXCLUDED.checkout_sessions;

-- name: SaveCheckoutVisit :exec
INSERT INTO commerce.analytics_pending_sessions(order_id,session_hash,started_at,channel,source,landing,device,country)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8);
