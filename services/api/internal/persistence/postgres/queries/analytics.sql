-- name: SetSessionTrafficZone :exec
-- LOCAL to the report transaction; validated even for an empty store.
SELECT set_config('TimeZone', sqlc.arg(shop_zone)::text, true);

-- name: ListSessionTraffic :many
-- The wider indexed UTC range avoids assuming that local midnight is unique
-- or exists. The actual date filter below uses the zone at each instant.
WITH local_buckets AS (
    SELECT bucket_start::date AS shop_day,
           channel, sessions, cart_sessions, checkout_sessions
    FROM commerce.analytics_session_buckets
    WHERE bucket_start >= timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp)
      AND bucket_start < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
)
SELECT to_char(shop_day, 'YYYY-MM-DD')::text AS day,
       coalesce(channel, '')::text AS channel_key,
       sum(sessions)::bigint AS sessions, sum(cart_sessions)::bigint AS cart_sessions,
       sum(checkout_sessions)::bigint AS checkout_sessions
FROM local_buckets
WHERE shop_day BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
GROUP BY GROUPING SETS ((shop_day), (shop_day, channel))
ORDER BY shop_day, grouping(channel) DESC, channel_key;

-- name: FirstSessionTrafficDay :one
-- The transaction uses the shop timezone for grouping and coverage.
SELECT coalesce(to_char(min(bucket_start), 'YYYY-MM-DD'), '')::text AS first_day
FROM commerce.analytics_session_buckets
;

-- name: ReportSessionHours :many
SELECT to_char(bucket_start, 'YYYY-MM-DD')::text AS day,
       date_part('hour', bucket_start)::int AS hour, channel,
       sum(sessions)::bigint AS sessions, sum(cart_sessions)::bigint AS cart_sessions,
       sum(checkout_sessions)::bigint AS checkout_sessions
FROM commerce.analytics_session_buckets
WHERE bucket_start >= timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp)
  AND bucket_start < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
  AND bucket_start::date BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
GROUP BY 1,2,channel ORDER BY 1,2,channel;
