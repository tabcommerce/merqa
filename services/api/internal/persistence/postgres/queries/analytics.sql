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
-- A conversion can arrive before the first closed traffic batch. A day
-- containing legacy visits has only partial coverage and stays unknown.
SELECT coalesce(to_char(min(bucket_start),'YYYY-MM-DD'),'')::text AS first_day,
       coalesce(to_char(greatest(min(bucket_start::date) FILTER (WHERE converted_sessions IS NOT NULL),
          max(bucket_start::date) FILTER (WHERE converted_sessions IS NULL)+1),'YYYY-MM-DD'),'')::text AS tracked_day,
       (count(converted_sessions)>0)::boolean AS tracking
FROM commerce.analytics_session_buckets WHERE sessions>0;

-- name: ReportSessionHours :many
SELECT to_char(bucket_start, 'YYYY-MM-DD')::text AS day,
       date_part('hour', bucket_start)::int AS hour,
       sum(sessions)::bigint AS sessions, sum(cart_sessions)::bigint AS cart_sessions,
       sum(checkout_sessions)::bigint AS checkout_sessions,
       coalesce(sum(converted_sessions),0)::bigint AS converted
FROM commerce.analytics_session_buckets
WHERE bucket_start >= timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp)
  AND bucket_start < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
  AND bucket_start::date BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
GROUP BY 1,2 ORDER BY 1,2;

-- name: ReportSessionGroups :many
-- Rank in PostgreSQL so even a year of distinct paths returns at most 50 groups.
WITH counts AS (
    SELECT d.kind::text AS kind, d.label::text AS label, sum(b.sessions)::bigint AS visits,
           sum(b.cart_sessions)::bigint AS carts, sum(b.checkout_sessions)::bigint AS checkouts,
           coalesce(sum(b.converted_sessions) FILTER (WHERE b.bucket_start::date >= nullif(sqlc.arg(tracked_day)::text,'')::date),0)::bigint AS converted
    FROM commerce.analytics_session_buckets b
    CROSS JOIN LATERAL (VALUES ('channel',b.channel),('source',b.source),('landing',b.landing),
                               ('device',b.device),('country',b.country)) AS d(kind,label)
    WHERE b.bucket_start >= timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp)
      AND b.bucket_start < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
      AND b.bucket_start::date BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
      AND (d.kind='channel' OR b.device<>'')
    GROUP BY d.kind,d.label HAVING sum(b.sessions)>0
), ranked AS (
    SELECT *,row_number() OVER (PARTITION BY kind ORDER BY visits DESC,label COLLATE "C") AS pos FROM counts
)
SELECT kind::text AS dimension,label::text AS name,visits,carts,checkouts,least(visits,converted)::bigint AS conversions
FROM ranked WHERE pos<=10 ORDER BY kind,pos;
