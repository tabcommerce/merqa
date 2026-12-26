-- The commerce report, read from the store's own orders. An order counts on the shop day it was created,
-- while it is processing, completed or refunded: a pending, on-hold, failed or cancelled order is not a sale.
-- Orders paid through the test gateway are left out of every figure and only counted beside them.
-- Amounts are decimals in the order's currency. An order in another currency than the shop's is divided by
-- the rate recorded on it (order currency units per shop unit); each amount of each order is rounded once,
-- in shop minor units, before anything is summed. shop_zone is a PostgreSQL zone name.

-- name: AnalyticsShopClock :one
-- The shop's calendar day and clock hour at one instant.
SELECT to_char(sqlc.arg(at)::timestamptz AT TIME ZONE sqlc.arg(shop_zone)::text, 'YYYY-MM-DD')::text AS today,
       date_part('hour', sqlc.arg(at)::timestamptz AT TIME ZONE sqlc.arg(shop_zone)::text)::int AS hour;

-- name: AnalyticsDayHours :many
-- The clock hours each shop day has. A day the clocks go forward lacks one.
SELECT DISTINCT to_char(t.at AT TIME ZONE sqlc.arg(shop_zone)::text, 'YYYY-MM-DD')::text AS day,
       date_part('hour', t.at AT TIME ZONE sqlc.arg(shop_zone)::text)::int AS hour
FROM generate_series(timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp),
                     timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp), interval '15 minutes') AS t(at)
WHERE (t.at AT TIME ZONE sqlc.arg(shop_zone)::text)::date BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
ORDER BY 1, 2;

-- name: AnalyticsOrderFacts :many
-- Order counts and sales per shop day, and per clock hour when by_hour is set (hour is 0 otherwise).
-- The wider UTC range only narrows the scan; the day filter uses the zone at each order's instant.
-- unconverted counts orders in another currency that carry no usable rate: their amounts are in no sum.
WITH eligible AS (
    SELECT o.created_at AT TIME ZONE sqlc.arg(shop_zone)::text AS local_at,
           coalesce(o.payment_method, '') = 'merqa_test' AS test,
           CASE WHEN o.currency IS NULL OR o.currency = sqlc.arg(currency)::text THEN 1::numeric
                WHEN o.exchange_rate ~ '^[0-9]+(\.[0-9]+)?$' THEN nullif(o.exchange_rate::numeric, 0) END AS rate,
           coalesce(o.total_amount, 0) AS total, coalesce(o.shipping_total, 0) AS shipping,
           coalesce(o.tax_total, 0) AS tax, coalesce(o.discount_total, 0) AS discount,
           coalesce(o.refunded_total, 0) AS refund, coalesce(r.tax, 0) AS refund_tax
    FROM commerce.orders o
    LEFT JOIN (SELECT f.order_id, sum(f.tax_amount) AS tax FROM commerce.order_refunds f
                GROUP BY f.order_id) r ON r.order_id = o.id
    WHERE o.order_state IN ('processing', 'completed', 'refunded')
      AND o.created_at >= timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp)
      AND o.created_at < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
), converted AS (
    SELECT e.local_at::date AS day, date_part('hour', e.local_at)::int AS hour, e.test, e.rate IS NULL AS unconverted,
           round(e.total * m.factor / e.rate) AS total, round(e.shipping * m.factor / e.rate) AS shipping,
           round(e.tax * m.factor / e.rate) AS tax, round(e.discount * m.factor / e.rate) AS discount,
           round(e.refund * m.factor / e.rate) AS refund, round((e.refund - e.refund_tax) * m.factor / e.rate) AS returns
    FROM eligible e CROSS JOIN (SELECT power(10::numeric, sqlc.arg(decimals)::int) AS factor) m
    WHERE e.local_at::date BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
)
SELECT to_char(c.day, 'YYYY-MM-DD')::text AS day,
       (CASE WHEN sqlc.arg(by_hour)::boolean THEN c.hour ELSE 0 END)::int AS hour,
       (count(*) FILTER (WHERE NOT c.test))::bigint AS orders,
       (count(*) FILTER (WHERE c.test))::bigint AS test_orders,
       (count(*) FILTER (WHERE NOT c.test AND c.unconverted))::bigint AS unconverted,
       coalesce(sum(c.total - c.refund) FILTER (WHERE NOT c.test), 0)::bigint AS sales,
       coalesce(sum(c.total) FILTER (WHERE NOT c.test), 0)::bigint AS sales_before_refunds,
       coalesce(sum(c.refund) FILTER (WHERE NOT c.test), 0)::bigint AS refunds,
       coalesce(sum(c.total - c.shipping - c.tax + c.discount) FILTER (WHERE NOT c.test), 0)::bigint AS gross_sales,
       coalesce(sum(c.discount) FILTER (WHERE NOT c.test), 0)::bigint AS discounts,
       coalesce(sum(c.returns) FILTER (WHERE NOT c.test), 0)::bigint AS returns,
       coalesce(sum(c.shipping) FILTER (WHERE NOT c.test), 0)::bigint AS shipping,
       coalesce(sum(c.tax - c.refund + c.returns) FILTER (WHERE NOT c.test), 0)::bigint AS taxes
FROM converted c
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: AnalyticsCustomerCohorts :one
-- Who ordered in each period: a customer whose first counted order falls in the period is new, one who
-- ordered before it is returning. A customer is the order's billing email, else its account; an order
-- with neither is counted as unknown. No identity leaves the query.
WITH eligible AS (
    SELECT (o.created_at AT TIME ZONE sqlc.arg(shop_zone)::text)::date AS day,
           CASE WHEN btrim(coalesce(o.billing_address->>'email', '')) <> '' THEN 'email:' || lower(btrim(o.billing_address->>'email'))
                WHEN o.customer_id > 0 THEN 'user:' || o.customer_id::text END AS customer
    FROM commerce.orders o
    WHERE o.order_state IN ('processing', 'completed', 'refunded')
      AND coalesce(o.payment_method, '') <> 'merqa_test'
      AND o.created_at < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
), known AS (
    SELECT min(e.day) AS first_day,
           bool_or(e.day BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date) AS in_current,
           bool_or(e.day BETWEEN sqlc.arg(previous_start)::text::date AND sqlc.arg(previous_end)::text::date) AS in_previous
    FROM eligible e WHERE e.customer IS NOT NULL GROUP BY e.customer
), cohorts AS (
    SELECT count(*) FILTER (WHERE k.in_current AND k.first_day >= sqlc.arg(start_day)::text::date) AS current_new,
           count(*) FILTER (WHERE k.in_current AND k.first_day < sqlc.arg(start_day)::text::date) AS current_returning,
           count(*) FILTER (WHERE k.in_previous AND k.first_day >= sqlc.arg(previous_start)::text::date) AS previous_new,
           count(*) FILTER (WHERE k.in_previous AND k.first_day < sqlc.arg(previous_start)::text::date) AS previous_returning
    FROM known k
), unknown AS (
    SELECT count(*) FILTER (WHERE e.day BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date) AS current_orders,
           count(*) FILTER (WHERE e.day BETWEEN sqlc.arg(previous_start)::text::date AND sqlc.arg(previous_end)::text::date) AS previous_orders
    FROM eligible e WHERE e.customer IS NULL
)
SELECT c.current_new::bigint AS current_new, c.current_returning::bigint AS current_returning,
       c.previous_new::bigint AS previous_new, c.previous_returning::bigint AS previous_returning,
       u.current_orders::bigint AS current_unknown, u.previous_orders::bigint AS previous_unknown
FROM cohorts c CROSS JOIN unknown u;

-- name: AnalyticsTopProducts :many
-- The 50 products and variants that sold most in the period: line totals with tax, less what was refunded
-- on the line. Lines keep the name they were sold under, so a deleted product still appears.
WITH grouped AS (
    SELECT coalesce(l.product_id, 0)::bigint AS product_id, coalesce(l.variant_id, 0)::bigint AS variant_id,
           coalesce(max(concat_ws(' - ', nullif(l.title, ''), nullif(l.variant_title, '')) COLLATE "C"), '')::text AS name,
           sum(coalesce(l.quantity, 0) - coalesce(l.refunded_qty, 0))::float8 AS quantity,
           sum(round((coalesce(l.total_net, 0) + coalesce(l.total_tax, 0) - coalesce(l.refunded_net, 0) - coalesce(l.refunded_tax, 0))
                     * power(10::numeric, sqlc.arg(decimals)::int) / o.rate))::bigint AS sales
    FROM (
        SELECT s.id,
               CASE WHEN s.currency IS NULL OR s.currency = sqlc.arg(currency)::text THEN 1::numeric
                    WHEN s.exchange_rate ~ '^[0-9]+(\.[0-9]+)?$' THEN nullif(s.exchange_rate::numeric, 0) END AS rate
        FROM commerce.orders s
        WHERE s.order_state IN ('processing', 'completed', 'refunded')
          AND coalesce(s.payment_method, '') <> 'merqa_test'
          AND s.created_at >= timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp)
          AND s.created_at < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
          AND (s.created_at AT TIME ZONE sqlc.arg(shop_zone)::text)::date BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
    ) o
    JOIN commerce.order_lines l ON l.order_id = o.id
    WHERE o.rate IS NOT NULL
    GROUP BY 1, 2
)
SELECT grouped.*, sum(grouped.sales) OVER ()::bigint AS product_sales_total
FROM grouped
ORDER BY 5 DESC, 1, 2
LIMIT 50;

-- name: AnalyticsLowStock :many
-- What is low on stock now, whatever the report's dates: active products and published variants that count
-- their own stock and hold no more than their threshold (the product's, else the shop's, else 2). The
-- first 50 by quantity; total counts them all.
WITH owners AS (
    SELECT p.id AS product_id, 0::bigint AS parent_id, p.title AS name, p.low_stock_threshold
    FROM commerce.products p
    WHERE p.status = 'active' AND p.manage_stock
    UNION ALL
    SELECT v.id, p.id, concat_ws(' - ', p.title, nullif(v.title, '')), p.low_stock_threshold
    FROM commerce.product_variants v
    JOIN commerce.products p ON p.id = v.product_id
    WHERE v.status = 'publish' AND p.status = 'active' AND v.manage_stock
), stock AS (
    SELECT o.product_id, o.parent_id, o.name, coalesce(b.quantity, 0) AS quantity,
           coalesce(o.low_stock_threshold, (SELECT s.low_stock_threshold FROM commerce.store_settings s), 2) AS threshold
    FROM owners o
    LEFT JOIN (SELECT q.owner_id, sum(q.quantity) AS quantity FROM commerce.stock_balances q
                GROUP BY q.owner_id) b ON b.owner_id = o.product_id
)
SELECT s.product_id::bigint AS product_id, s.parent_id::bigint AS parent_id, s.name::text AS name,
       s.quantity::float8 AS quantity, s.threshold::float8 AS threshold, count(*) OVER () AS total
FROM stock s
WHERE s.quantity <= s.threshold
ORDER BY s.quantity, s.product_id
LIMIT 50;
