DROP TRIGGER post_refund_money ON commerce.order_refund_allocations;
DROP TRIGGER post_refund_money ON commerce.order_refunds;
DROP TRIGGER freeze_component_money ON commerce.order_discount_allocations;
DROP TRIGGER freeze_component_money ON commerce.order_discounts;
DROP TRIGGER freeze_component_money ON commerce.order_shipping_lines;
DROP TRIGGER freeze_component_money ON commerce.order_lines;
DROP TRIGGER freeze_order_money ON commerce.orders;
DROP FUNCTION commerce.post_refund_money(),commerce.freeze_component_money(),commerce.freeze_order_money();
DROP FUNCTION commerce.shop_minor(numeric,integer,text);
ALTER TABLE commerce.order_refund_allocations DROP COLUMN shop_net_minor, DROP COLUMN shop_tax_minor;
ALTER TABLE commerce.order_refunds DROP COLUMN shop_amount_minor, DROP COLUMN shop_tax_minor;
ALTER TABLE commerce.order_discount_allocations DROP COLUMN shop_amount_minor, DROP COLUMN shop_refunded_minor;
ALTER TABLE commerce.order_discounts DROP COLUMN shop_discount_minor, DROP COLUMN shop_discount_tax_minor;
ALTER TABLE commerce.order_shipping_lines DROP COLUMN shop_amount_minor, DROP COLUMN shop_tax_minor;
ALTER TABLE commerce.order_lines
 DROP COLUMN shop_unit_price_minor, DROP COLUMN shop_subtotal_net_minor, DROP COLUMN shop_total_net_minor,
 DROP COLUMN shop_subtotal_tax_minor, DROP COLUMN shop_total_tax_minor;
ALTER TABLE commerce.orders
 DROP COLUMN shop_subtotal_minor, DROP COLUMN shop_discount_minor, DROP COLUMN shop_discount_tax_minor,
 DROP COLUMN shop_shipping_minor, DROP COLUMN shop_shipping_tax_minor, DROP COLUMN shop_tax_minor, DROP COLUMN shop_refunded_minor;
