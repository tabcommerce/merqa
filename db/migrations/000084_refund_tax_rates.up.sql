-- previous-release: 38016ca9a19a68a509be4a78850b87f4fb878f00
-- The old manual refund arrays recorded the tax total but not its rates.
-- Never replace provider receipts, explicit allocations, or an aggregate-only
-- order with no original rate evidence.
CREATE TEMP TABLE refund_tax_repair ON COMMIT DROP AS
WITH missing AS (
    SELECT a.id,a.refund_id,a.tax,coalesce(o.price_decimals,2) AS places,
           coalesce(l.total_tax,s.tax) AS original_tax,
           l.taxes_by_rate AS item_rates,s.taxes_by_rate AS shipping_rates
    FROM commerce.order_refund_allocations a
    JOIN commerce.order_refunds r ON r.id=a.refund_id
    JOIN commerce.orders o ON o.id=a.order_id
    LEFT JOIN commerce.order_lines l ON l.id=a.line_id
    LEFT JOIN commerce.order_shipping_lines s ON s.id=a.shipping_id
    WHERE r.ledger_refund_id IS NULL AND a.tax>0 AND a.taxes_by_rate='{}'
), rates AS (
    SELECT m.id,m.refund_id,m.tax,m.places,m.original_tax,x.rate_id,round(x.weight,6) AS weight
    FROM missing m CROSS JOIN LATERAL (
        SELECT (v->>'rate_id')::bigint AS rate_id,(v->>'total')::numeric AS weight
        FROM jsonb_array_elements(nullif(m.item_rates,'null')) v
        UNION ALL
        SELECT key::bigint,value::numeric FROM jsonb_each_text(nullif(m.shipping_rates,'null'))
    ) x
)
SELECT id,refund_id,tax,places,jsonb_object_agg(rate_id,weight) AS weights,
       count(*) FILTER (WHERE weight>0) AS positive,
       count(*)=count(DISTINCT rate_id) AND bool_and(rate_id>0 AND weight IS NOT NULL AND weight>=0)
       -- Manual postings used six decimal places before minor-unit allocation.
       AND tax<=greatest(original_tax,round(original_tax,places))
       AND (count(*) FILTER (WHERE weight>0)=1 OR tax=round(original_tax,places)) AS certain
FROM rates GROUP BY id,refund_id,tax,places,original_tax;

DO $$
DECLARE unresolved bigint;
BEGIN
    SELECT min(refund_id) INTO unresolved FROM refund_tax_repair
    WHERE certain IS NOT TRUE OR positive=0;
    IF unresolved IS NOT NULL THEN
        RAISE EXCEPTION 'Review historical refund tax allocation for refund % before upgrading', unresolved;
    END IF;
END $$;

-- With one positive rate, every refunded cent belongs to it. With several,
-- only a full tax refund is attributable. Match orderTaxShares by distributing
-- original minor units by largest remainder, ties to the lower rate ID.
ALTER TABLE commerce.order_refund_allocations DISABLE TRIGGER post_refund_money;
WITH shares AS (
    SELECT r.id,r.tax,r.positive,r.places,t.key AS rate,t.value::numeric AS weight,
           r.tax*power(10::numeric,r.places) AS units,
           sum(t.value::numeric) OVER (PARTITION BY r.id) AS basis
    FROM refund_tax_repair r CROSS JOIN LATERAL jsonb_each_text(r.weights) t
    WHERE t.value::numeric>0
), ranked AS (
    SELECT *,div(units*weight,basis) AS whole,
           row_number() OVER (PARTITION BY id ORDER BY mod(units*weight,basis) DESC,rate::bigint) AS priority
    FROM shares
), amounts AS (
    SELECT id,rate,CASE WHEN positive=1 THEN tax ELSE
        (whole+CASE WHEN priority<=units-sum(whole) OVER (PARTITION BY id) THEN 1 ELSE 0 END)
        /power(10::numeric,places) END AS amount
    FROM ranked
)
UPDATE commerce.order_refund_allocations a SET taxes_by_rate=restored.rates
FROM (SELECT id,jsonb_object_agg(rate,amount) AS rates FROM amounts GROUP BY id) restored
WHERE a.id=restored.id;
ALTER TABLE commerce.order_refund_allocations ENABLE TRIGGER post_refund_money;
