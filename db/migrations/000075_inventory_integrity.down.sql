DO $$
BEGIN
    IF EXISTS(SELECT FROM commerce.stock_restock_pending) THEN
        RAISE EXCEPTION 'reconcile outstanding refund stock movements before downgrade';
    END IF;
END $$;
DROP FUNCTION commerce.online_stock(bigint,bigint);
DROP TRIGGER guard_stock_retirement ON commerce.products;
DROP TRIGGER guard_stock_retirement ON commerce.product_variants;
DROP TRIGGER guard_stock_retirement ON commerce.stock_owners;
DROP FUNCTION commerce.guard_stock_retirement();
DROP FUNCTION commerce.stock_committed(bigint);
DROP TABLE commerce.stock_restock_pending;
DROP INDEX commerce.live_hold_owner, commerce.stock_pending_documents, commerce.stock_pending_lines;
-- Downgrade must not discard historical commands for retired owners.
ALTER TABLE commerce.stock_commands ADD CONSTRAINT stock_commands_store_id_origin_key_owner_id_location_id_fkey
 FOREIGN KEY(owner_id,location_id) REFERENCES commerce.stock_balances(owner_id,location_id) ON DELETE CASCADE;
ALTER TABLE commerce.order_return_lines
 DROP COLUMN fulfillment_id, DROP COLUMN order_id, DROP COLUMN other_qty,
 ALTER COLUMN authorized_qty DROP NOT NULL,
 ALTER COLUMN received_qty DROP NOT NULL, ALTER COLUMN received_qty DROP DEFAULT,
 ALTER COLUMN restocked_qty DROP NOT NULL, ALTER COLUMN restocked_qty DROP DEFAULT,
 ALTER COLUMN damaged_qty DROP NOT NULL, ALTER COLUMN damaged_qty DROP DEFAULT,
 ADD CONSTRAINT order_return_lines_store_id_line_id_fkey FOREIGN KEY(line_id) REFERENCES commerce.order_lines(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
 ADD CONSTRAINT order_return_lines_store_id_return_id_fkey FOREIGN KEY(return_id) REFERENCES commerce.order_returns(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE commerce.shipping_labels DROP CONSTRAINT label_shipment,
 ADD CONSTRAINT shipping_labels_fulfillment_id_fkey FOREIGN KEY(fulfillment_id) REFERENCES commerce.order_fulfillments(id) DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE commerce.order_fulfillment_plans DROP CONSTRAINT plan_source_line,
 DROP CONSTRAINT plan_quantity_positive, ALTER COLUMN quantity DROP NOT NULL,
 ADD CONSTRAINT order_fulfillment_plans_store_id_line_id_fkey FOREIGN KEY(line_id) REFERENCES commerce.order_lines(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE commerce.order_fulfillments ADD COLUMN items jsonb;
UPDATE commerce.order_fulfillments SET items=commerce.shipment_items(id);
SET CONSTRAINTS ALL IMMEDIATE;
DROP FUNCTION commerce.shipment_items(uuid);
DROP TABLE commerce.order_fulfillment_lines;
ALTER TABLE commerce.order_fulfillments DROP CONSTRAINT shipments_order_id_id;
ALTER TABLE commerce.order_returns DROP CONSTRAINT returns_order_id_id;
ALTER TABLE commerce.order_lines DROP CONSTRAINT order_lines_order_id_id;

CREATE INDEX order_fulfillments_order ON commerce.order_fulfillments(order_id);
CREATE INDEX order_returns_order ON commerce.order_returns(order_id);
CREATE INDEX stock_holds_owner ON commerce.stock_holds(owner_id);
