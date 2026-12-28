-- previous-release: ddd20ff4020d43c2d67415da3c73615280fce92c
-- Before 76, manual orders and checkouts without a market always used
-- shop money. A named market could sell another currency even at parity.
-- Accept a matching settings revision already in force at checkout, or
-- the matching primary market if its document has not since changed.
CREATE TEMP TABLE legacy_shop_money ON COMMIT DROP AS
SELECT o.id, o.price_decimals AS places, o.exchange_rate AS rate
FROM commerce.orders o
LEFT JOIN commerce.store_settings s ON s.updated_at <= o.created_at
LEFT JOIN public.store_markets m ON m.updated_at <= o.created_at
WHERE o.shop_currency IS NULL AND o.currency ~ '^[A-Z]{3}$'
  AND o.price_decimals BETWEEN 0 AND 6 AND o.exchange_rate ~ '^1(\.0{1,12})?$'
  AND (
    (o.source='admin' AND o.checkout_id IS NULL AND o.market_id='')
    OR (o.source='storefront' AND o.checkout_id IS NOT NULL AND (
      o.market_id=''
      -- Unrelated settings can exist before either money field is set.
      -- A partial or conflicting override still blocks market fallback.
      OR (o.market_id<>'' AND CASE WHEN s.currency IS NOT NULL OR s.price_decimals IS NOT NULL THEN
          (s.currency,s.price_decimals)=(o.currency,o.price_decimals)
        ELSE m.markets @> jsonb_build_array(jsonb_build_object(
          'id',o.market_id,'primary',true,'currency',o.currency,'currency_decimals',o.price_decimals))
        END)
    ))
  );

-- Only the upgrade transaction may fill previously absent snapshots.
-- Keep the original order, rate, totals, receipt IDs and posting dates.
ALTER TABLE commerce.orders DISABLE TRIGGER freeze_order_money;
UPDATE commerce.orders o SET
 shop_currency=o.currency, shop_price_decimals=b.places,
 shop_total_minor=commerce.shop_minor(o.total_amount,b.places,b.rate),
 shop_subtotal_minor=commerce.shop_minor(o.subtotal_amount,b.places,b.rate),
 shop_discount_minor=commerce.shop_minor(o.discount_total,b.places,b.rate),
 shop_discount_tax_minor=commerce.shop_minor(o.discount_tax,b.places,b.rate),
 shop_shipping_minor=commerce.shop_minor(o.shipping_total,b.places,b.rate),
 shop_shipping_tax_minor=commerce.shop_minor(o.shipping_tax,b.places,b.rate),
 shop_tax_minor=commerce.shop_minor(o.tax_total,b.places,b.rate),
 shop_refunded_minor=commerce.shop_minor(o.refunded_total,b.places,b.rate)
FROM legacy_shop_money b WHERE o.id=b.id;
ALTER TABLE commerce.orders ENABLE TRIGGER freeze_order_money;

-- Invoke freeze_component_money for every component of just these orders.
UPDATE commerce.order_lines l SET shop_unit_price_minor=NULL
FROM legacy_shop_money b WHERE l.order_id=b.id;
UPDATE commerce.order_shipping_lines s SET shop_amount_minor=NULL
FROM legacy_shop_money b WHERE s.order_id=b.id;
UPDATE commerce.order_discounts d SET shop_discount_minor=NULL
FROM legacy_shop_money b WHERE d.order_id=b.id;
UPDATE commerce.order_discount_allocations a SET shop_amount_minor=NULL
FROM commerce.order_lines l JOIN legacy_shop_money b ON b.id=l.order_id
WHERE a.order_line_id=l.id;

-- Match the posting rule in 83 even for sub-minor-unit allocations.
-- Round cumulative amounts in ID order, independently per line.
ALTER TABLE commerce.order_refunds DISABLE TRIGGER post_refund_money;
WITH history AS (
 SELECT r.id,r.amount,r.tax_amount,b.places,b.rate,
        sum(r.amount) OVER w AS gross,sum(r.tax_amount) OVER w AS tax
 FROM commerce.order_refunds r JOIN legacy_shop_money b ON b.id=r.order_id
 WINDOW w AS (PARTITION BY r.order_id ORDER BY r.id ROWS UNBOUNDED PRECEDING)
)
UPDATE commerce.order_refunds r SET
 shop_amount_minor=commerce.shop_minor(h.gross,h.places,h.rate)-commerce.shop_minor(h.gross-h.amount,h.places,h.rate),
 shop_tax_minor=commerce.shop_minor(h.tax,h.places,h.rate)-commerce.shop_minor(h.tax-h.tax_amount,h.places,h.rate)
FROM history h WHERE r.id=h.id;
ALTER TABLE commerce.order_refunds ENABLE TRIGGER post_refund_money;

ALTER TABLE commerce.order_refund_allocations DISABLE TRIGGER post_refund_money;
WITH history AS (
 SELECT a.id,a.net,a.tax,b.places,b.rate,
        sum(a.net) OVER w AS net_to_date,sum(a.tax) OVER w AS tax_to_date
 FROM commerce.order_refund_allocations a JOIN legacy_shop_money b ON b.id=a.order_id
 WINDOW w AS (PARTITION BY a.order_id,a.line_id,a.shipping_id ORDER BY a.id ROWS UNBOUNDED PRECEDING)
)
UPDATE commerce.order_refund_allocations a SET
 shop_net_minor=commerce.shop_minor(h.net_to_date,h.places,h.rate)-commerce.shop_minor(h.net_to_date-h.net,h.places,h.rate),
 shop_tax_minor=commerce.shop_minor(h.tax_to_date,h.places,h.rate)-commerce.shop_minor(h.tax_to_date-h.tax,h.places,h.rate)
FROM history h WHERE a.id=h.id;
ALTER TABLE commerce.order_refund_allocations ENABLE TRIGGER post_refund_money;
