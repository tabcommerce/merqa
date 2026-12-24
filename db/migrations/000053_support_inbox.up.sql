-- Message context expires with the message. Account or order erasure removes the reference.
ALTER TABLE commerce.support_messages
 ADD COLUMN customer_id bigint REFERENCES commerce.customers(id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED,
 ADD COLUMN order_id bigint REFERENCES commerce.orders(id) ON DELETE SET NULL DEFERRABLE INITIALLY DEFERRED,
 ADD CONSTRAINT support_guest_context CHECK (actor_kind='guest' OR (customer_id IS NULL AND order_id IS NULL));
CREATE INDEX support_customer ON commerce.support_messages(customer_id) WHERE customer_id IS NOT NULL;
CREATE INDEX support_order ON commerce.support_messages(order_id) WHERE order_id IS NOT NULL;
CREATE INDEX support_literal ON commerce.support_messages USING gin (lower(body) public.gin_trgm_ops) WHERE body<>'';

-- Postgres delivers notifications after commit. No transcript, cookie or customer identifiers.
CREATE FUNCTION commerce.support_changed() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 PERFORM pg_notify('merqa_support',NEW.conversation_id::text);
 RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION commerce.support_changed() FROM PUBLIC;
CREATE TRIGGER support_changed AFTER INSERT ON commerce.support_messages
 FOR EACH ROW EXECUTE FUNCTION commerce.support_changed();
