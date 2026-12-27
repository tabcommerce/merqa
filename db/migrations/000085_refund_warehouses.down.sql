DROP FUNCTION commerce.reserve_refund_stock(bigint,bigint,integer);
ALTER TABLE commerce.order_fulfillment_plans DROP COLUMN refund_shipped,DROP COLUMN refund_unshipped;
