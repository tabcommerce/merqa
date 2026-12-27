-- Run on a stopped offline copy in a read-only, repeatable-read transaction.
-- No names, addresses, tokens or provider references leave the database.
-- Compare "facts" before and after the migration. Counts in "review" require
-- separate investigation and must never be interpreted as successful repairs.
WITH journal AS (
 SELECT version,dirty FROM public.schema_migrations
), structure AS (
 SELECT to_regclass('commerce.product_media') IS NOT NULL AS gallery,
        EXISTS (SELECT FROM pg_attribute WHERE attrelid='commerce.orders'::regclass
                AND attname='archived' AND NOT attisdropped) AS annotations,
        to_regclass('commerce.sale_items') IS NOT NULL AS sales,
        to_regclass('commerce.order_refund_allocations') IS NOT NULL AS allocations,
        to_regclass('commerce.stock_identities') IS NOT NULL AS inventory,
        EXISTS (SELECT FROM pg_attribute WHERE attrelid='commerce.order_lines'::regclass
                AND attname='shop_total_net_minor' AND NOT attisdropped) AS component_money
), posted AS (
 SELECT order_id,sum(amount) AS amount,count(*) AS receipts
 FROM commerce.order_refunds GROUP BY order_id
), by_currency AS (
 SELECT o.currency,o.price_decimals,
        count(*) AS orders,count(o.total_amount) AS priced,
        sum(o.total_amount)::text AS total,sum(o.refunded_total)::text AS refunded,
        sum(coalesce(p.receipts,0)) AS receipts,sum(coalesce(p.amount,0))::text AS posted,
        count(*) FILTER (WHERE coalesce(o.refunded_total,0)<>coalesce(p.amount,0)
                       OR o.refunded_total>o.total_amount) AS mismatches
 FROM commerce.orders o LEFT JOIN posted p ON p.order_id=o.id GROUP BY 1,2
), balances AS (
 SELECT location_id,count(*) AS owners,sum(quantity) AS units,
        sum(least(quantity,0)) AS debt FROM commerce.stock_balances GROUP BY location_id
), claims AS (
 SELECT discount_id,count(*) AS n FROM commerce.discount_redemptions WHERE status='claimed' GROUP BY 1
)
SELECT jsonb_build_object(
 'version',j.version,'dirty',j.dirty,
 'recognized',coalesce((SELECT count(*)=1 FROM journal) AND NOT j.dirty AND
     j.version IN (59,60,71,72,73,83) AND s.gallery=(j.version>=60)
     AND s.annotations=(j.version>=61) AND s.sales=(j.version>=73)
     AND s.allocations=(j.version>=76) AND s.inventory=(j.version>=82)
     AND s.component_money=(j.version>=83),false),
 'facts',jsonb_build_object(
    'currencies',coalesce((SELECT jsonb_agg(to_jsonb(b) ORDER BY b.currency,b.price_decimals) FROM by_currency b),'[]'),
    'locations',coalesce((SELECT jsonb_agg(to_jsonb(b) ORDER BY b.location_id) FROM balances b),'[]'),
    'products',(SELECT count(*) FROM commerce.products),
    'variants',(SELECT count(*) FROM commerce.product_variants),
    'prices',(SELECT count(*) FROM commerce.catalog_prices),
    'order_lines',(SELECT count(*) FROM commerce.order_lines),
    'shipments',(SELECT count(*) FROM commerce.order_fulfillments),
    'forms',(SELECT count(*) FROM commerce.form_submissions),
    'claims',(SELECT coalesce(sum(n),0) FROM claims)),
 'review',jsonb_build_object(
    'refund_mismatches',(SELECT coalesce(sum(mismatches),0) FROM by_currency),
    'unlinked_holds',(SELECT count(*) FROM commerce.stock_holds h
       WHERE NOT EXISTS (SELECT FROM commerce.stock_owners o WHERE o.owner_id=h.owner_id)),
    'discount_mismatches',(SELECT count(*) FROM commerce.discount_usage u FULL JOIN claims c USING(discount_id)
        WHERE coalesce(u.used,0)<>coalesce(c.n,0)),
    'unposted_refunds',(SELECT count(*) FROM commerce.payment_refunds WHERE state IN ('pending','confirmed')),
    'payment_backlog',(SELECT count(*) FROM commerce.payment_outbox WHERE state<>'done'))
) FROM journal j CROSS JOIN structure s;
