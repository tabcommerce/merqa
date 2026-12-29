-- Use the exact receipt, including its currency and original minor units.
-- A projected command has exactly one order posting and vice versa.
, projected AS (
 SELECT p.command_id,p.woo_refund_id,p.amount_minor,p.lines,p.refund_reference,
        c.woo_order_id,c.checkout_id,c.payment_reference,c.currency,c.currency_scale,
        c.captured_minor,c.original_lines,c.id AS receipt_id,
        CASE WHEN (SELECT version FROM public.schema_migrations)>=92 THEN
           (SELECT a.frozen_quote#>>'{Quote,payment_part}' FROM commerce.checkout_attempts a
            WHERE (a.checkout_id,a.quote_revision,a.attempt_id)=(c.checkout_id,c.quote_revision,c.attempt_id))
        END AS part
 FROM commerce.payment_refunds p LEFT JOIN commerce.payment_captures c ON c.id=p.receipt_id
 WHERE p.state='projected'
), receipts AS (
 SELECT r.order_id,r.id,r.amount,r.tax_amount,r.ledger_refund_id,
        coalesce(o.price_decimals,2) AS places,CASE WHEN p.part IS NOT NULL THEN p.receipt_id END AS instalment,p.original_lines,p.currency_scale
 FROM commerce.order_refunds r JOIN commerce.orders o ON o.id=r.order_id
 LEFT JOIN projected p ON p.command_id=r.ledger_refund_id
), lines AS (
 SELECT a.*,r.ledger_refund_id,r.places,l.quantity AS sold,
        coalesce(l.total_net,s.amount) AS net_due,coalesce(l.total_tax,s.tax) AS tax_due,
        l.taxes_by_rate AS item_rates,s.taxes_by_rate AS shipping_rates,
        r.original_lines,r.currency_scale,r.instalment,
        coalesce(r.original_lines->a.line_id::text,r.original_lines->('shipping:'||a.shipping_id),
                 r.original_lines->('-'||a.shipping_id)) AS captured
 FROM allocations a JOIN receipts r ON r.id=a.refund_id AND r.order_id=a.order_id
 LEFT JOIN commerce.order_lines l ON l.id=a.line_id AND l.order_id=a.order_id
 LEFT JOIN commerce.order_shipping_lines s ON s.id=a.shipping_id AND s.order_id=a.order_id
), totals AS (
 SELECT l.*,
   sum(quantity) OVER (PARTITION BY order_id,line_id,shipping_id) AS sold_units,
   sum(quantity) OVER line AS units,sum(net) OVER line AS refunded_net,sum(tax) OVER line AS refunded_tax
 FROM lines l WINDOW line AS (PARTITION BY order_id,line_id,shipping_id,instalment)
), payment_items AS (
 -- The historical format uses negative shipping keys. Missing taxes and
 -- an empty tax map both mean no tax. Preserve every other component.
 SELECT p.command_id,p.woo_order_id,
        CASE WHEN (SELECT version FROM public.schema_migrations)<76
             THEN regexp_replace(e.key,'^-','shipping:') ELSE e.key END AS item,
        e.value->'quantity' AS quantity,e.value->'net' AS net,
        coalesce(nullif(e.value->'taxes','null'),'{}') AS rates
 FROM projected p CROSS JOIN LATERAL jsonb_each(p.lines) e
), order_items AS (
 SELECT ledger_refund_id,order_id,coalesce(line_id::text,'shipping:'||shipping_id) AS item,
        to_jsonb(quantity) AS quantity,to_jsonb(net*power(10::numeric,places)) AS net,
        coalesce((SELECT jsonb_object_agg(key,value::numeric*power(10::numeric,places))
                  FROM jsonb_each_text(rates)),'{}') AS rates
 FROM lines WHERE ledger_refund_id IS NOT NULL
), tax_basis AS (
 -- Preserve the exact captured cents. For offline sales, apportion the
 -- rounded line tax by six-place weights as orderTaxShares does. Use one
 -- basis per original line, regardless of the number of partial refunds.
 SELECT DISTINCT order_id,line_id,shipping_id,instalment,places,tax_due,item_rates,shipping_rates,captured
 FROM lines WHERE tax>0 OR rates<>'{}'
), weights AS (
 SELECT b.order_id,b.line_id,b.shipping_id,b.instalment,t.rate,t.weight,
        CASE WHEN b.captured IS NULL THEN round(b.tax_due*power(10::numeric,b.places)) END AS units,
        sum(t.weight) OVER source AS basis,
        count(*) OVER (PARTITION BY b.order_id,b.line_id,b.shipping_id,b.instalment,t.rate) AS copies
 FROM tax_basis b CROSS JOIN LATERAL (
   SELECT (v->>'rate_id')::bigint AS rate,round((v->>'total')::numeric,6) AS weight
   FROM jsonb_array_elements(nullif(b.item_rates,'null')) v WHERE b.captured IS NULL
   UNION ALL
   SELECT key::bigint,round(value::numeric,6) FROM jsonb_each_text(nullif(b.shipping_rates,'null'))
   WHERE b.captured IS NULL
   UNION ALL
   SELECT key::bigint,value::numeric FROM jsonb_each_text(nullif(b.captured->'taxes','null'))
 ) t WINDOW source AS (PARTITION BY b.order_id,b.line_id,b.shipping_id,b.instalment)
), ranked AS (
 SELECT *,div(units*weight,nullif(basis,0)) AS whole,
        row_number() OVER (PARTITION BY order_id,line_id,shipping_id,instalment
         ORDER BY mod(units*weight,nullif(basis,0)) DESC,rate) AS priority
 FROM weights
), limits AS (
 SELECT *,CASE WHEN units IS NULL THEN weight
        ELSE whole+CASE WHEN priority<=units-sum(whole) OVER (PARTITION BY order_id,line_id,shipping_id,instalment)
                        THEN 1 ELSE 0 END END AS ceiling
 FROM ranked
), posted_rates AS (
 SELECT l.order_id,l.line_id,l.shipping_id,l.instalment,t.key,l.places,
        min(t.value::numeric) AS smallest,sum(t.value::numeric) AS used
 FROM lines l CROSS JOIN LATERAL jsonb_each_text(l.rates) t
 GROUP BY l.order_id,l.line_id,l.shipping_id,l.instalment,t.key,l.places
), invalid AS (
 SELECT order_id FROM source_invalid
 UNION
 SELECT order_id FROM frozen_invalid
 UNION
 -- Check both directions. An orphan must not disappear in an inner join.
 SELECT coalesce(r.order_id,p.woo_order_id) FROM projected p
 FULL JOIN (SELECT * FROM commerce.order_refunds WHERE ledger_refund_id IS NOT NULL) r
 ON r.ledger_refund_id=p.command_id
 LEFT JOIN commerce.orders o ON o.id=r.order_id
 WHERE r.id IS NULL OR p.command_id IS NULL OR p.original_lines IS NULL
    OR (r.order_id,r.id,o.checkout_id::text,
        CASE WHEN p.part='deposit' THEN to_jsonb(o)#>>'{business_purchase,deposit_reference}' ELSE o.provider_reference END,o.currency,o.price_decimals)
        IS DISTINCT FROM
       (p.woo_order_id,p.woo_refund_id,p.checkout_id,p.payment_reference,p.currency,p.currency_scale)
    OR (r.provider_reference IS NOT NULL AND r.provider_reference IS DISTINCT FROM p.refund_reference)
    OR r.amount*power(10::numeric,o.price_decimals) IS DISTINCT FROM p.amount_minor
    OR CASE WHEN p.part IS NULL THEN o.total_amount*power(10::numeric,o.price_decimals) IS DISTINCT FROM p.captured_minor
            ELSE p.part NOT IN ('deposit','balance')
              OR to_jsonb(o)#>>'{business_purchase,deposit_received}' IS DISTINCT FROM 'true'
              OR ((to_jsonb(o)->'business_purchase'->>(p.part||'_amount'))::numeric*power(10::numeric,o.price_decimals)) IS DISTINCT FROM p.captured_minor
              OR (to_jsonb(o)#>>'{business_purchase,deposit_amount}')::numeric+
                 (to_jsonb(o)#>>'{business_purchase,balance_amount}')::numeric IS DISTINCT FROM o.total_amount
       END
 UNION
 SELECT coalesce(a.order_id,p.woo_order_id) FROM payment_items p FULL JOIN order_items a
 ON (p.command_id,p.item)=(a.ledger_refund_id,a.item)
 WHERE a.item IS NULL OR p.item IS NULL OR
       (p.quantity,p.net,p.rates) IS DISTINCT FROM (a.quantity,a.net,a.rates)
 UNION
 SELECT order_id FROM limits
 WHERE rate IS NULL OR rate<=0 OR weight IS NULL OR weight<0 OR copies<>1
    OR (units>0 AND basis=0)
 UNION
 SELECT r.order_id FROM posted_rates r LEFT JOIN limits t
 ON t.order_id=r.order_id AND t.instalment IS NOT DISTINCT FROM r.instalment AND t.line_id IS NOT DISTINCT FROM r.line_id
 AND t.shipping_id IS NOT DISTINCT FROM r.shipping_id AND t.rate::text=r.key
 WHERE t.ceiling IS NULL OR r.smallest<0 OR round(r.used*power(10::numeric,r.places))>t.ceiling
 UNION
 -- The order and refund headers must agree, independently of allocations.
 SELECT o.id FROM commerce.orders o LEFT JOIN (
   SELECT order_id,sum(amount) AS posted FROM receipts GROUP BY order_id
 ) r ON r.order_id=o.id
 WHERE coalesce(o.refunded_total,0)<>coalesce(r.posted,0) OR o.refunded_total>o.total_amount
 UNION
 -- An offline adjustment can leave cash unallocated. It cannot assign
 -- more than the header or borrow the surplus from a different refund.
 SELECT r.order_id FROM receipts r LEFT JOIN allocations a ON a.refund_id=r.id
 GROUP BY r.order_id,r.id,r.amount,r.tax_amount,r.ledger_refund_id
 HAVING r.amount IS NULL OR r.amount<0 OR coalesce(sum(a.net+a.tax),0)>r.amount
    OR (r.ledger_refund_id IS NOT NULL AND coalesce(sum(a.net+a.tax),0)<>r.amount)
    -- Cash may be unallocated, tax may not. Keep the full decimal precision.
    -- Before 76 the payment projector omitted the header tax. Its original
    -- receipt (checked above) supplies that number during conversion.
    OR (coalesce(r.tax_amount,0)<>coalesce(sum(a.tax),0)
        AND NOT (r.tax_amount IS NULL AND r.ledger_refund_id IS NOT NULL
                 AND (SELECT version FROM public.schema_migrations)<76))
 UNION
 -- The actual captured amounts take precedence over re-rounded order tax.
 SELECT order_id FROM totals
 WHERE num_nonnulls(line_id,shipping_id)<>1 OR quantity IS NULL OR quantity<0
    OR net IS NULL OR net<0 OR tax IS NULL OR tax<0
    OR (line_id IS NOT NULL AND (sold IS NULL OR sold_units>sold))
    OR (shipping_id IS NOT NULL AND quantity<>0)
    OR net_due IS NULL OR (tax_due IS NULL AND refunded_tax>0)
    OR CASE WHEN original_lines IS NULL THEN
       refunded_net>greatest(net_due,round(net_due,places))
       OR refunded_tax>greatest(tax_due,round(coalesce(tax_due,0),places))
       ELSE captured->>'net' IS NULL OR currency_scale IS DISTINCT FROM places
         OR units>coalesce((captured->>'quantity')::bigint,0)
         OR refunded_net*power(10::numeric,places)>(captured->>'net')::numeric
         OR refunded_tax*power(10::numeric,places)>coalesce((
            SELECT sum(value::numeric) FROM jsonb_each_text(nullif(captured->'taxes','null'))),0)
       END
    OR (rates<>'{}' AND ((SELECT sum(value::numeric) FROM jsonb_each_text(rates)) IS DISTINCT FROM tax
       OR EXISTS (SELECT FROM jsonb_each_text(rates) WHERE value IS NULL)))
 UNION
 -- Only migration 84 can reconstruct missing manual rates. An original
 -- aggregate without a rate breakdown stays aggregate-only.
 SELECT l.order_id FROM lines l JOIN limits t ON t.order_id=l.order_id AND t.instalment IS NOT DISTINCT FROM l.instalment
 AND t.line_id IS NOT DISTINCT FROM l.line_id AND t.shipping_id IS NOT DISTINCT FROM l.shipping_id
 WHERE l.ledger_refund_id IS NULL AND l.tax>0 AND l.rates='{}'
 GROUP BY l.order_id,l.refund_id,l.line_id,l.shipping_id,l.tax,l.tax_due,l.places
 HAVING (SELECT version FROM public.schema_migrations)>=84
     OR count(*) FILTER (WHERE weight>0)=0
     OR (count(*) FILTER (WHERE weight>0)>1 AND l.tax<>round(l.tax_due,l.places))
)
SELECT count(*) AS mismatches FROM invalid
