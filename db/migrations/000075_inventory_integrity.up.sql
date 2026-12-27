-- previous-release: 86c9c159ce596808336c650eb13e5f8fca99329e
-- A fulfillment and every line in it must belong to the same order.
ALTER TABLE commerce.order_lines ADD CONSTRAINT order_lines_order_id_id UNIQUE(order_id,id);
ALTER TABLE commerce.order_fulfillments ADD CONSTRAINT shipments_order_id_id UNIQUE(order_id,id);
ALTER TABLE commerce.order_returns ADD CONSTRAINT returns_order_id_id UNIQUE(order_id,id);
ALTER TABLE commerce.order_fulfillment_plans
    DROP CONSTRAINT order_fulfillment_plans_store_id_line_id_fkey,
    ALTER COLUMN quantity SET NOT NULL,
    ADD CONSTRAINT plan_quantity_positive CHECK (quantity>0),
    ADD CONSTRAINT plan_source_line FOREIGN KEY (order_id,line_id)
        REFERENCES commerce.order_lines(order_id,id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE commerce.shipping_labels
    DROP CONSTRAINT shipping_labels_fulfillment_id_fkey,
    ADD CONSTRAINT label_shipment FOREIGN KEY (order_id,fulfillment_id)
        REFERENCES commerce.order_fulfillments(order_id,id) DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE commerce.order_fulfillment_lines (
    order_id bigint NOT NULL,
    fulfillment_id uuid NOT NULL,
    line_id bigint NOT NULL,
    position integer NOT NULL CHECK (position>0),
    quantity integer NOT NULL CHECK (quantity>0),
    PRIMARY KEY(fulfillment_id,line_id),
    UNIQUE(order_id,fulfillment_id,line_id),
    UNIQUE(fulfillment_id,position) DEFERRABLE INITIALLY DEFERRED,
    FOREIGN KEY(order_id,fulfillment_id) REFERENCES commerce.order_fulfillments(order_id,id)
        ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
    FOREIGN KEY(order_id,line_id) REFERENCES commerce.order_lines(order_id,id) DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX shipped_source ON commerce.order_fulfillment_lines(order_id,line_id);
INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
SELECT f.order_id,f.id,(item->>'line_id')::bigint,ord,(item->>'quantity')::int
FROM commerce.order_fulfillments f CROSS JOIN LATERAL jsonb_array_elements(f.items) WITH ORDINALITY AS a(item,ord);
ALTER TABLE commerce.order_fulfillments DROP COLUMN items;

-- JSON exists only at the projection boundary. Keep the merchant's display order.
CREATE FUNCTION commerce.shipment_items(shipment uuid) RETURNS jsonb
LANGUAGE sql STABLE SET search_path=pg_catalog,pg_temp AS $$
    SELECT coalesce(jsonb_agg(jsonb_build_object('line_id',line_id,'quantity',quantity) ORDER BY position),'[]'::jsonb)
    FROM commerce.order_fulfillment_lines WHERE fulfillment_id=shipment
$$;

ALTER TABLE commerce.order_return_lines ADD COLUMN order_id bigint, ADD COLUMN fulfillment_id uuid,
    ADD COLUMN other_qty integer NOT NULL DEFAULT 0;
-- Unknown historic shipments stay unknown. Never infer the first warehouse of a split shipment.
UPDATE commerce.order_return_lines l SET order_id=r.order_id,
    fulfillment_id=(SELECT CASE WHEN count(*)=1 THEN (array_agg(f.fulfillment_id))[1] END
                   FROM commerce.order_fulfillment_lines f WHERE f.order_id=r.order_id AND f.line_id=l.line_id),
    received_qty=coalesce(l.received_qty,0),restocked_qty=coalesce(l.restocked_qty,0),damaged_qty=coalesce(l.damaged_qty,0),
    other_qty=coalesce(l.received_qty,0)-coalesce(l.restocked_qty,0)-coalesce(l.damaged_qty,0)
FROM commerce.order_returns r WHERE r.id=l.return_id;
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE commerce.order_return_lines
    DROP CONSTRAINT order_return_lines_store_id_line_id_fkey,
    DROP CONSTRAINT order_return_lines_store_id_return_id_fkey,
    ALTER COLUMN order_id SET NOT NULL,
    ALTER COLUMN authorized_qty SET NOT NULL,
    ALTER COLUMN received_qty SET NOT NULL, ALTER COLUMN received_qty SET DEFAULT 0,
    ALTER COLUMN restocked_qty SET NOT NULL, ALTER COLUMN restocked_qty SET DEFAULT 0,
    ALTER COLUMN damaged_qty SET NOT NULL, ALTER COLUMN damaged_qty SET DEFAULT 0,
    ADD CONSTRAINT return_units CHECK (authorized_qty>0 AND received_qty BETWEEN 0 AND authorized_qty AND
        restocked_qty>=0 AND damaged_qty>=0 AND other_qty>=0 AND received_qty=restocked_qty::bigint+damaged_qty+other_qty),
    ADD CONSTRAINT return_source_line FOREIGN KEY(order_id,line_id)
        REFERENCES commerce.order_lines(order_id,id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
    ADD CONSTRAINT return_header FOREIGN KEY(order_id,return_id)
        REFERENCES commerce.order_returns(order_id,id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
    ADD CONSTRAINT return_shipment FOREIGN KEY(order_id,fulfillment_id,line_id)
        REFERENCES commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id) DEFERRABLE INITIALLY DEFERRED;

-- A confirmed payment is final even when inventory cannot yet be restored.
-- These entries describe the exact outstanding movement, never another refund.
CREATE TABLE commerce.stock_restock_pending (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id bigint NOT NULL,
    command_id uuid NOT NULL,
    line_id bigint NOT NULL,
    owner_id bigint NOT NULL,
    location_id bigint NOT NULL,
    quantity integer NOT NULL CHECK (quantity>0),
    UNIQUE(command_id,line_id,owner_id,location_id),
    FOREIGN KEY(order_id,line_id) REFERENCES commerce.order_lines(order_id,id) DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX pending_stock_order ON commerce.stock_restock_pending(order_id);
-- A completed command is historical evidence even after an owner is retired.
ALTER TABLE commerce.stock_commands DROP CONSTRAINT stock_commands_store_id_origin_key_owner_id_location_id_fkey;
CREATE INDEX stock_pending_lines ON commerce.order_lines(owner_id) WHERE deducted_qty>0;
CREATE INDEX stock_pending_documents ON commerce.stock_document_lines(owner_id,document_id);
CREATE INDEX live_hold_owner ON commerce.stock_holds(owner_id,location_id,expires_at);

CREATE FUNCTION commerce.stock_committed(owner bigint) RETURNS boolean
LANGUAGE sql STABLE SET search_path=pg_catalog,pg_temp AS $$
    SELECT EXISTS(SELECT FROM commerce.stock_holds WHERE owner_id=owner AND (expires_at IS NULL OR expires_at>now()))
        OR EXISTS(SELECT FROM commerce.order_lines WHERE owner_id=owner AND deducted_qty>0)
        OR EXISTS(SELECT FROM commerce.stock_restock_pending WHERE owner_id=owner)
        OR EXISTS(SELECT FROM commerce.stock_commands WHERE owner_id=owner AND state IN ('partial_or_unknown','recount'))
        OR EXISTS(SELECT FROM commerce.stock_document_lines l JOIN commerce.stock_documents d ON d.id=l.document_id
                  WHERE l.owner_id=owner AND d.status IN ('draft','ordered','partially_received','in_transit')
                  AND coalesce(l.ordered_qty,0)>coalesce(l.received_qty,0)+coalesce(l.returned_qty,0))
$$;
CREATE FUNCTION commerce.guard_stock_retirement() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE target bigint;
BEGIN
    IF TG_TABLE_NAME='stock_owners' THEN
        target:=OLD.owner_id;
    ELSE
        IF TG_OP='UPDATE' AND (NOT coalesce(OLD.manage_stock,false) OR coalesce(NEW.manage_stock,false)) THEN
            RETURN NEW;
        END IF;
        target:=OLD.id;
        PERFORM FROM commerce.stock_owners WHERE owner_id=target FOR UPDATE;
    END IF;
    IF commerce.stock_committed(target) THEN
        RAISE EXCEPTION 'stock has outstanding commitments' USING ERRCODE='23503';
    END IF;
    IF TG_OP='UPDATE' THEN RETURN NEW; END IF;
    RETURN OLD;
END $$;
REVOKE ALL ON FUNCTION commerce.guard_stock_retirement() FROM PUBLIC;
CREATE TRIGGER guard_stock_retirement BEFORE DELETE ON commerce.stock_owners FOR EACH ROW EXECUTE FUNCTION commerce.guard_stock_retirement();
CREATE TRIGGER guard_stock_retirement BEFORE DELETE OR UPDATE OF manage_stock ON commerce.products FOR EACH ROW EXECUTE FUNCTION commerce.guard_stock_retirement();
CREATE TRIGGER guard_stock_retirement BEFORE DELETE OR UPDATE OF manage_stock ON commerce.product_variants FOR EACH ROW EXECUTE FUNCTION commerce.guard_stock_retirement();

-- Only positive named online supply is sellable. A negative unassigned
-- correction and unsourced commitments consume this pool once per owner.
-- Only the checkout renewing or settling a reservation may exclude its own order.
CREATE FUNCTION commerce.online_stock(owner bigint, except_order bigint DEFAULT NULL) RETURNS bigint
LANGUAGE sql STABLE SET search_path=pg_catalog,pg_temp AS $$
    SELECT greatest(0,coalesce(sum(CASE WHEN b.location_id=0 THEN least(0,b.quantity)
        ELSE greatest(0,b.quantity-coalesce((SELECT sum(h.quantity) FROM commerce.stock_holds h
        WHERE h.owner_id=owner AND (except_order IS NULL OR h.order_id IS DISTINCT FROM except_order)
        AND h.location_id=b.location_id AND (h.expires_at IS NULL OR h.expires_at>now())),0)) END),0)
        -coalesce((SELECT sum(h.quantity) FROM commerce.stock_holds h WHERE h.owner_id=owner
            AND (except_order IS NULL OR h.order_id IS DISTINCT FROM except_order)
            AND coalesce(h.location_id,0)=0 AND (h.expires_at IS NULL OR h.expires_at>now())),0))::bigint
    FROM commerce.stock_balances b JOIN commerce.stock_locations l USING(location_id)
    WHERE b.owner_id=owner AND (b.location_id=0 OR (l.active AND l.fulfills_online))
$$;

-- The new composite keys cover these left-prefix lookups.
DROP INDEX commerce.order_fulfillments_order, commerce.order_returns_order, commerce.stock_holds_owner;
