-- name: ImportHistoricalOrder :one
WITH data AS (
 SELECT (b->>'number')::text AS number,
 (b->>'customer_id')::bigint AS customer_id,
 (b->>'order_state')::text AS order_state,
 (b->>'funds_state')::text AS funds_state,
 (b->>'currency')::text AS currency,
 (b->>'price_decimals')::smallint AS price_decimals,
 (b->'billing_address')::jsonb AS billing_address,
 (b->'shipping_address')::jsonb AS shipping_address,
 (b->>'subtotal_amount')::numeric AS subtotal_amount,
 (b->>'discount_total')::numeric AS discount_total,
 (b->>'discount_tax')::numeric AS discount_tax,
 (b->>'shipping_total')::numeric AS shipping_total,
 (b->>'shipping_tax')::numeric AS shipping_tax,
 (b->>'tax_total')::numeric AS tax_total,
 (b->>'total_amount')::numeric AS total_amount,
 (b->>'refunded_total')::numeric AS refunded_total,
 (b->>'created_at')::timestamptz AS created_at,
 (b->>'completed_at')::timestamptz AS completed_at FROM (SELECT @header::jsonb AS b) input
), changed AS (
 UPDATE commerce.orders o SET
 number=d.number,
 customer_id=d.customer_id,
 order_state=d.order_state,
 funds_state=d.funds_state,
 currency=d.currency,
 price_decimals=d.price_decimals,
 billing_address=d.billing_address,
 shipping_address=d.shipping_address,
 subtotal_amount=d.subtotal_amount,
 discount_total=d.discount_total,
 discount_tax=d.discount_tax,
 shipping_total=d.shipping_total,
 shipping_tax=d.shipping_tax,
 tax_total=d.tax_total,
 total_amount=d.total_amount,
 refunded_total=d.refunded_total,
 created_at=d.created_at,
 completed_at=d.completed_at,version=o.version+1,updated_at=now()
 FROM data d WHERE o.id = @target_id::bigint AND o.source= @import_source::text
 RETURNING o.id
), created AS (
 INSERT INTO commerce.orders(source,stock_state,order_key,number,customer_id,order_state,funds_state,currency,price_decimals,billing_address,shipping_address,subtotal_amount,discount_total,discount_tax,shipping_total,shipping_tax,tax_total,total_amount,refunded_total,created_at,completed_at)
 SELECT @import_source::text,'none',gen_random_uuid()::text,d.number,d.customer_id,d.order_state,d.funds_state,d.currency,d.price_decimals,d.billing_address,d.shipping_address,d.subtotal_amount,d.discount_total,d.discount_tax,d.shipping_total,d.shipping_tax,d.tax_total,d.total_amount,d.refunded_total,d.created_at,d.completed_at FROM data d WHERE @target_id::bigint=0 RETURNING id
)
SELECT id FROM changed UNION ALL SELECT id FROM created;

-- name: ClearHistoricalCoupons :exec
DELETE FROM commerce.order_discounts WHERE order_id = @order_id;

-- name: ImportHistoricalCoupons :exec
INSERT INTO commerce.order_discounts(order_id,code,title,discount_amount,discount_tax)
SELECT @order_id,code,code,amount,tax FROM jsonb_to_recordset(@coupons::jsonb) AS c(code text,amount numeric,tax numeric);

-- name: ClearHistoricalRefunds :exec
DELETE FROM commerce.order_refunds WHERE order_id = @order_id AND kind= @import_source::text;

-- name: ImportHistoricalRefunds :exec
INSERT INTO commerce.order_refunds(order_id,kind,amount,created_at,restocked,lines,shipping_lines)
SELECT @order_id,@import_source::text,amount,created_at,false,'[]','[]' FROM jsonb_to_recordset(@refunds::jsonb) AS r(amount numeric,created_at timestamptz);
