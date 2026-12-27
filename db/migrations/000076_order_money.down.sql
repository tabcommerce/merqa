-- Reconstitute the prior wire formats before retiring the allocation table.
DROP VIEW commerce.order_line_sales,commerce.order_shipping_sales;
ALTER TABLE commerce.order_lines ADD COLUMN refunded_qty integer,ADD COLUMN refunded_net numeric(20,6),ADD COLUMN refunded_tax numeric(20,6);
ALTER TABLE commerce.order_shipping_lines ADD COLUMN refunded_total numeric(20,6),ADD COLUMN refunded_tax numeric(20,6);
ALTER TABLE commerce.order_refunds ADD COLUMN lines jsonb,ADD COLUMN shipping_lines jsonb;
UPDATE commerce.order_lines l SET refunded_qty=a.qty,refunded_net=a.net,refunded_tax=a.tax
 FROM (SELECT a.line_id,sum(a.quantity) qty,sum(a.net) net,sum(a.tax) tax
 FROM commerce.order_refund_allocations a JOIN commerce.order_refunds r ON r.id=a.refund_id
 WHERE r.ledger_refund_id IS NULL GROUP BY a.line_id) a WHERE l.id=a.line_id;
UPDATE commerce.order_shipping_lines l SET refunded_total=a.net,refunded_tax=a.tax
 FROM (SELECT shipping_id,sum(net) net,sum(tax) tax FROM commerce.order_refund_allocations GROUP BY shipping_id) a WHERE l.id=a.shipping_id;
UPDATE commerce.order_refunds r SET
 lines=CASE WHEN r.ledger_refund_id IS NOT NULL THEN coalesce((SELECT jsonb_object_agg(coalesce(a.line_id,-a.shipping_id)::text,
 jsonb_build_object('quantity',a.quantity,'net',round(a.net*power(10::numeric,o.price_decimals))::bigint,
 'taxes',(SELECT jsonb_object_agg(t.key,round(t.value::numeric*power(10::numeric,o.price_decimals))::bigint)
 FROM jsonb_each_text(a.taxes_by_rate) t))) FROM commerce.order_refund_allocations a WHERE a.refund_id=r.id),'{}')
 ELSE coalesce((SELECT jsonb_agg(jsonb_build_object('line_id',a.line_id,'quantity',a.quantity,'net',a.net::text,'tax',a.tax::text) ORDER BY a.id)
 FROM commerce.order_refund_allocations a WHERE a.refund_id=r.id AND a.line_id IS NOT NULL),'[]') END,
 shipping_lines=coalesce((SELECT jsonb_agg(jsonb_build_object('line_id',a.shipping_id,'net',a.net::text,'tax',a.tax::text) ORDER BY a.id)
 FROM commerce.order_refund_allocations a WHERE a.refund_id=r.id AND a.shipping_id IS NOT NULL AND r.ledger_refund_id IS NULL),'[]')
 FROM commerce.orders o WHERE o.id=r.order_id;
SET CONSTRAINTS ALL IMMEDIATE;
-- Re-evaluate the private sample gate for both listing and reserving a file.
-- Launching the shop or selecting a provider retires all simulated access.
CREATE OR REPLACE VIEW commerce.download_access AS
 SELECT x.*, (x.eligible AND (x.expires IS NULL OR x.expires>statement_timestamp())
 AND (x.max_downloads=0 OR x.used<x.max_downloads)) AS available
 FROM (SELECT g.*,l.order_id,l.title,l.product_id,o.customer_id,o.number,f.name,f.bytes,
 greatest(g.extended_until,o.paid_at + NULLIF(g.lifetime_days,0)*interval '1 day') AS expires,
 coalesce(o.funds_state IN ('paid','captured','partially_refunded') AND o.paid_at IS NOT NULL
 AND o.order_state NOT IN ('cancelled','failed','draft','checkout-draft')
 AND o.cancelled_at IS NULL AND g.revoked_at IS NULL
 AND (o.payment_method IS DISTINCT FROM 'merqa_test' OR EXISTS (
   SELECT FROM public.stores WHERE samples_installed AND password_enabled AND sample_payment
 ))
 AND NOT ('dispute'=ANY(coalesce(o.fulfillment_holds,'{}')))
 AND coalesce(l.refunded_qty,0)<l.quantity,false) AS eligible
 FROM commerce.download_grants g JOIN commerce.order_lines l ON l.id=g.line_id
 JOIN commerce.orders o ON o.id=l.order_id JOIN commerce.digital_files f ON f.id=g.file_id) x;
DROP VIEW commerce.refund_review;
DROP TABLE commerce.order_refund_allocations;
DROP TRIGGER bind_refund_account ON commerce.payment_refunds;
DROP FUNCTION commerce.bind_refund_account();
ALTER TABLE commerce.payment_refunds DROP COLUMN refund_account;
ALTER TABLE commerce.order_refunds DROP CONSTRAINT refund_header_order,DROP CONSTRAINT refund_ledger_command;
CREATE INDEX order_refunds_order ON commerce.order_refunds(order_id);
CREATE INDEX order_shipping_lines_order ON commerce.order_shipping_lines(order_id);
ALTER TABLE commerce.order_shipping_lines DROP CONSTRAINT refund_shipping_order;
ALTER TABLE commerce.orders DROP COLUMN shop_total_minor,DROP COLUMN shop_price_decimals,DROP COLUMN shop_currency;

-- Change the line namespace once. Neither the external command identity nor
-- a confirmation's reference, amount, state or dispatch fence changes.
UPDATE commerce.payment_captures t SET original_lines=(SELECT jsonb_object_agg(regexp_replace(k.key,'^shipping:','-'),k.value)
 FROM jsonb_each(t.original_lines) k)
 WHERE EXISTS (SELECT FROM jsonb_object_keys(CASE WHEN jsonb_typeof(t.original_lines)='object' THEN t.original_lines ELSE '{}' END) x WHERE x ~ '^shipping:[1-9][0-9]*$');
UPDATE commerce.payment_refunds t SET lines=(SELECT jsonb_object_agg(regexp_replace(k.key,'^shipping:','-'),k.value)
 FROM jsonb_each(t.lines) k)
 WHERE EXISTS (SELECT FROM jsonb_object_keys(CASE WHEN jsonb_typeof(t.lines)='object' THEN t.lines ELSE '{}' END) x WHERE x ~ '^shipping:[1-9][0-9]*$');
UPDATE commerce.checkout_commands t SET woo_receipt=jsonb_set(t.woo_receipt,'{original_lines}',(SELECT jsonb_object_agg(regexp_replace(k.key,'^shipping:','-'),k.value)
 FROM jsonb_each(t.woo_receipt->'original_lines') k))
 WHERE EXISTS (SELECT FROM jsonb_object_keys(CASE WHEN jsonb_typeof(t.woo_receipt->'original_lines')='object' THEN t.woo_receipt->'original_lines' ELSE '{}' END) x WHERE x ~ '^shipping:[1-9][0-9]*$');
