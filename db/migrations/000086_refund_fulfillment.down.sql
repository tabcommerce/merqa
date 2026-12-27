DROP TRIGGER classify_refund_units ON commerce.order_refund_allocations;
DROP FUNCTION commerce.classify_refund_units();
DROP VIEW commerce.order_line_fulfillment;
DROP INDEX commerce.return_line_receipts;
ALTER TABLE commerce.order_refund_allocations DROP COLUMN cancelled_qty,DROP COLUMN matched_return_qty;
