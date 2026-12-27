DROP FUNCTION commerce.valid_restock_sources(bigint);
DROP VIEW commerce.order_line_shipping;
DROP TRIGGER lock_refund_fulfillment ON commerce.payment_refunds;
DROP FUNCTION commerce.lock_refund_fulfillment();
DROP INDEX commerce.refund_stock_by_order;
