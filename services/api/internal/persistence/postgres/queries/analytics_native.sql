-- The commerce report, read from the store's own orders. An order counts on the shop day it was created,
-- while it is processing, completed or refunded: a pending, on-hold, failed or cancelled order is not a sale.
-- Eligibility depends on order state, independent of the payment gateway.
-- The order and each posted refund own their accounting amounts. Never use
-- today's exchange rate to reinterpret a historical shop amount. Unknown
-- accounting currencies are shown separately in original currency.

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
-- Count every eligible order. Money and the AOV denominator share one unit filter.
WITH eligible AS (
    SELECT o.created_at AT TIME ZONE sqlc.arg(shop_zone)::text AS local_at,
           (o.shop_currency=sqlc.arg(currency)::text AND o.shop_price_decimals=sqlc.arg(decimals)::int) AS in_unit,
           coalesce(o.shop_total_minor,0) AS total, coalesce(o.shop_shipping_minor,0) AS shipping,
           coalesce(o.shop_tax_minor,0) AS tax, coalesce(o.shop_discount_minor,0) AS discount,
           coalesce(o.shop_refunded_minor,0) AS refund, coalesce(r.tax,0) AS refund_tax
    FROM commerce.orders o
    LEFT JOIN (SELECT f.order_id, sum(f.shop_tax_minor) AS tax FROM commerce.order_refunds f
                GROUP BY f.order_id) r ON r.order_id = o.id
    WHERE o.order_state IN ('processing', 'completed', 'refunded')
      AND o.created_at >= timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp)
      AND o.created_at < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
), converted AS (
    SELECT e.local_at::date AS day, date_part('hour', e.local_at)::int AS hour,
           e.in_unit,e.total,e.shipping,e.tax,e.discount,e.refund,e.refund-e.refund_tax AS returns
    FROM eligible e
    WHERE e.local_at::date BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
)
SELECT to_char(c.day, 'YYYY-MM-DD')::text AS day,
       (CASE WHEN sqlc.arg(by_hour)::boolean THEN c.hour ELSE 0 END)::int AS hour,
       (count(*))::bigint AS orders,
       count(*) FILTER (WHERE c.in_unit)::bigint AS sales_orders,
       coalesce(sum(c.total - c.refund) FILTER (WHERE c.in_unit), 0)::bigint AS sales,
       coalesce(sum(c.total) FILTER (WHERE c.in_unit), 0)::bigint AS sales_before_refunds,
       coalesce(sum(c.refund) FILTER (WHERE c.in_unit), 0)::bigint AS refunds,
       coalesce(sum(c.total - c.shipping - c.tax + c.discount) FILTER (WHERE c.in_unit), 0)::bigint AS gross_sales,
       coalesce(sum(c.discount) FILTER (WHERE c.in_unit), 0)::bigint AS discounts,
       coalesce(sum(c.returns) FILTER (WHERE c.in_unit), 0)::bigint AS returns,
       coalesce(sum(c.shipping) FILTER (WHERE c.in_unit), 0)::bigint AS shipping,
       coalesce(sum(c.tax - c.refund + c.returns) FILTER (WHERE c.in_unit), 0)::bigint AS taxes
FROM converted c
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: AnalyticsOtherCurrencies :many
-- Missing accounting evidence remains a subtotal of the original tender.
-- No current store setting participates in this conversion.
WITH other AS (
 SELECT (o.created_at AT TIME ZONE sqlc.arg(shop_zone)::text)::date AS day,
        coalesce(o.shop_currency,o.currency,'') AS unit,
        coalesce(o.shop_price_decimals,o.price_decimals,6)::int AS places,
        o.shop_currency IS NULL AS unknown_basis,
        coalesce(o.total_amount,0) AS total,o.shop_total_minor,coalesce(o.refunded_total,0) AS refund,
        o.shop_refunded_minor
 FROM commerce.orders o
 WHERE o.order_state IN ('processing','completed','refunded')
   AND (o.shop_currency IS DISTINCT FROM sqlc.arg(currency)::text OR o.shop_price_decimals IS DISTINCT FROM sqlc.arg(decimals)::int)
   AND o.created_at >= timezone('UTC',(sqlc.arg(start_day)::text::date-1)::timestamp)
   AND o.created_at < timezone('UTC',(sqlc.arg(end_day)::text::date+2)::timestamp)
)
SELECT (a.day>=sqlc.arg(current_start)::text::date)::boolean AS in_current,
       a.unit::text AS currency,a.places::int AS decimals,a.unknown_basis::boolean AS unknown_basis,
       count(*)::bigint AS orders,
       sum(CASE WHEN a.unknown_basis THEN round(a.total*power(10::numeric,a.places))
                ELSE coalesce(a.shop_total_minor,0) END)::bigint AS gross,
       sum(CASE WHEN a.unknown_basis THEN round(a.refund*power(10::numeric,a.places))
                ELSE coalesce(a.shop_refunded_minor,0) END)::bigint AS refunds
FROM other a WHERE a.day BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
GROUP BY 1,2,3,4 ORDER BY 1,2,3,4;

-- name: AnalyticsRefundsByDate :many
-- A posting counts once, whatever its allocations or the order's current status.
-- Cumulative rounding already happened under the order lock at posting.
WITH posted AS (
    SELECT (f.created_at AT TIME ZONE sqlc.arg(shop_zone)::text)::date AS day,
           coalesce(o.shop_currency,o.currency,'') AS unit,
           coalesce(o.shop_price_decimals,o.price_decimals,6)::int AS places,
           o.shop_currency IS NULL AS unknown_basis,
           CASE WHEN o.shop_currency IS NULL
                THEN round(coalesce(f.amount,0)*power(10::numeric,coalesce(o.price_decimals,6)))
                ELSE coalesce(f.shop_amount_minor,0) END AS amount
    FROM commerce.order_refunds f JOIN commerce.orders o ON o.id=f.order_id
    WHERE f.created_at >= timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp)
      AND f.created_at < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
)
SELECT to_char(p.day, 'YYYY-MM-DD')::text AS day, p.unit::text AS currency, p.places::int AS decimals,
       p.unknown_basis::boolean AS unknown_basis, sum(p.amount)::bigint AS amount, count(*)::bigint AS receipts
FROM posted p
WHERE p.day BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
GROUP BY 1, 2, 3, 4
ORDER BY 1, 2, 3, 4;

-- name: AnalyticsCustomerCohorts :one
-- Who ordered in each period: a customer whose first counted order falls in the period is new, one who
-- ordered before it is returning. The linked profile survives address
-- changes. Never infer an erased link from a billing address.
WITH eligible AS (
    SELECT (o.created_at AT TIME ZONE sqlc.arg(shop_zone)::text)::date AS day,
           o.customer_id AS customer
    FROM commerce.orders o
    WHERE o.order_state IN ('processing', 'completed', 'refunded')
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
           sum(coalesce(l.quantity,0) - coalesce(a.qty,0))::float8 AS quantity,
           sum(coalesce(l.shop_total_net_minor,0) + coalesce(l.shop_total_tax_minor,0) - coalesce(a.refunds,0))::bigint AS sales
    FROM (
        SELECT s.id
        FROM commerce.orders s
        WHERE s.order_state IN ('processing', 'completed', 'refunded')
          AND s.shop_currency=sqlc.arg(currency)::text AND s.shop_price_decimals=sqlc.arg(decimals)::int
          AND s.created_at >= timezone('UTC', (sqlc.arg(start_day)::text::date - 1)::timestamp)
          AND s.created_at < timezone('UTC', (sqlc.arg(end_day)::text::date + 2)::timestamp)
          AND (s.created_at AT TIME ZONE sqlc.arg(shop_zone)::text)::date BETWEEN sqlc.arg(start_day)::text::date AND sqlc.arg(end_day)::text::date
    ) o
    JOIN commerce.order_lines l ON l.order_id=o.id
    LEFT JOIN LATERAL (
       SELECT sum(r.quantity) AS qty,sum(r.shop_net_minor+r.shop_tax_minor) AS refunds
       FROM commerce.order_refund_allocations r WHERE r.order_id=l.order_id AND r.line_id=l.id
    ) a ON true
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
