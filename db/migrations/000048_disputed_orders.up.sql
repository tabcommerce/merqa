-- A payment dispute blocks fulfilment even before its asynchronous order hold
-- arrives. Expose only order IDs to the merchant API, never the payment data.
CREATE INDEX payment_captures_disputed_order ON commerce.payment_captures(woo_order_id)
 WHERE woo_order_id IS NOT NULL AND jsonb_path_exists(disputes, '$.* ? (@ != "cleared")');

CREATE VIEW commerce.disputed_orders WITH (security_barrier=true) AS
 SELECT woo_order_id AS order_id FROM commerce.payment_captures
 WHERE woo_order_id IS NOT NULL AND jsonb_path_exists(disputes, '$.* ? (@ != "cleared")');
