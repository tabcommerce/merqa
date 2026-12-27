-- Migration 83 freezes differences of cumulative conversions in posting
-- order. Receipts round per order, allocations per item or shipping line.
-- Never add the independently rounded shop amounts to check the receipt.
, frozen_tax AS (
 SELECT order_id,tax_amount AS tax,shop_tax_minor,
        sum(tax_amount) OVER (PARTITION BY order_id ORDER BY id) AS cumulative
 FROM commerce.order_refunds
 UNION ALL
 SELECT order_id,tax,shop_tax_minor,
        sum(tax) OVER (PARTITION BY order_id,line_id,shipping_id ORDER BY id)
 FROM commerce.order_refund_allocations
), frozen_invalid AS (
 SELECT f.order_id FROM frozen_tax f JOIN commerce.orders o ON o.id=f.order_id
 WHERE f.shop_tax_minor IS DISTINCT FROM
       commerce.shop_minor(f.cumulative,o.shop_price_decimals,o.exchange_rate)
       -commerce.shop_minor(f.cumulative-f.tax,o.shop_price_decimals,o.exchange_rate)
)
