DROP TRIGGER support_changed ON commerce.support_messages;
DROP FUNCTION commerce.support_changed();
DROP INDEX commerce.support_literal;
ALTER TABLE commerce.support_messages DROP COLUMN customer_id, DROP COLUMN order_id;
