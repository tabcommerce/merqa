, receipts AS (
 SELECT r.order_id,r.id,r.amount,r.ledger_refund_id,
        coalesce(o.price_decimals,2) AS places,c.original_lines,c.currency_scale
 FROM commerce.order_refunds r JOIN commerce.orders o ON o.id=r.order_id
 LEFT JOIN commerce.payment_refunds p ON p.command_id=r.ledger_refund_id
 LEFT JOIN commerce.payment_captures c ON c.id=p.receipt_id AND c.woo_order_id=o.id
), lines AS (
 SELECT a.*,r.ledger_refund_id,r.places,l.quantity AS sold,
        coalesce(l.total_net,s.amount) AS net_due,coalesce(l.total_tax,s.tax) AS tax_due,
        l.taxes_by_rate AS item_rates,s.taxes_by_rate AS shipping_rates,
        r.original_lines,r.currency_scale,
        coalesce(r.original_lines->a.line_id::text,r.original_lines->('shipping:'||a.shipping_id),
                 r.original_lines->('-'||a.shipping_id)) AS captured
 FROM allocations a JOIN receipts r ON r.id=a.refund_id AND r.order_id=a.order_id
 LEFT JOIN commerce.order_lines l ON l.id=a.line_id AND l.order_id=a.order_id
 LEFT JOIN commerce.order_shipping_lines s ON s.id=a.shipping_id AND s.order_id=a.order_id
), totals AS (
 SELECT l.*,
   sum(quantity) OVER line AS units,sum(net) OVER line AS refunded_net,sum(tax) OVER line AS refunded_tax
 FROM lines l WINDOW line AS (PARTITION BY order_id,line_id,shipping_id)
), invalid AS (
 -- The order and refund headers must agree, independently of allocations.
 SELECT o.id FROM commerce.orders o LEFT JOIN (
   SELECT order_id,sum(amount) AS posted FROM receipts GROUP BY order_id
 ) r ON r.order_id=o.id
 WHERE coalesce(o.refunded_total,0)<>coalesce(r.posted,0) OR o.refunded_total>o.total_amount
 UNION
 -- An offline adjustment can leave cash unallocated. It cannot assign
 -- more than the header or borrow the surplus from a different refund.
 SELECT r.order_id FROM receipts r LEFT JOIN allocations a ON a.refund_id=r.id
 GROUP BY r.order_id,r.id,r.amount,r.ledger_refund_id
 HAVING r.amount IS NULL OR r.amount<0 OR coalesce(sum(a.net+a.tax),0)>r.amount
    OR (r.ledger_refund_id IS NOT NULL AND coalesce(sum(a.net+a.tax),0)<>r.amount)
 UNION
 -- The actual captured amounts take precedence over re-rounded order tax.
 SELECT order_id FROM totals
 WHERE num_nonnulls(line_id,shipping_id)<>1 OR quantity IS NULL OR quantity<0
    OR net IS NULL OR net<0 OR tax IS NULL OR tax<0
    OR (line_id IS NOT NULL AND (sold IS NULL OR units>sold))
    OR (shipping_id IS NOT NULL AND quantity<>0)
    OR net_due IS NULL OR (tax_due IS NULL AND refunded_tax>0)
    OR CASE WHEN original_lines IS NULL THEN
       refunded_net>greatest(net_due,round(net_due,places))
       OR refunded_tax>greatest(tax_due,round(coalesce(tax_due,0),places))
       ELSE captured->>'net' IS NULL OR currency_scale IS DISTINCT FROM places
         OR refunded_net*power(10::numeric,places)>(captured->>'net')::numeric
         OR refunded_tax*power(10::numeric,places)>coalesce((
            SELECT sum(value::numeric) FROM jsonb_each_text(nullif(captured->'taxes','null'))),0)
       END
    OR (rates<>'{}' AND (SELECT sum(value::numeric) FROM jsonb_each_text(rates))<>tax)
 UNION
 -- Empty original breakdowns carry aggregate tax only. A missing allocation
 -- with several positive rates can be recovered only for the full tax.
 SELECT l.order_id FROM lines l CROSS JOIN LATERAL (
    SELECT (v->>'rate_id')::bigint AS rate,round((v->>'total')::numeric,6) AS weight
    FROM jsonb_array_elements(nullif(l.item_rates,'null')) v
    UNION ALL
    SELECT key::bigint,round(value::numeric,6) FROM jsonb_each_text(nullif(l.shipping_rates,'null'))
 ) t
 WHERE l.ledger_refund_id IS NULL AND l.tax>0 AND l.rates='{}'
 GROUP BY l.order_id,l.refund_id,l.line_id,l.shipping_id,l.tax,l.tax_due,l.places
 HAVING count(*)<>count(DISTINCT rate) OR bool_or(rate<=0 OR weight IS NULL OR weight<0)
     OR count(*) FILTER (WHERE weight>0)=0
     OR (count(*) FILTER (WHERE weight>0)>1 AND l.tax<>round(l.tax_due,l.places))
)
SELECT count(*) AS mismatches FROM invalid
