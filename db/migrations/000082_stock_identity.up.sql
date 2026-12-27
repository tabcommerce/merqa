-- previous-release: 86c9c159ce596808336c650eb13e5f8fca99329e
-- The public product/variant number can be reused. A stock owner's identity
-- survives retirement and never follows that number to a new catalog item.
CREATE TABLE commerce.stock_identities (
    inventory_id uuid PRIMARY KEY,
    owner_id bigint NOT NULL,
    retired_at timestamptz,
    UNIQUE(owner_id,inventory_id)
);
CREATE UNIQUE INDEX stock_identity_active ON commerce.stock_identities(owner_id) WHERE retired_at IS NULL;

ALTER TABLE commerce.stock_owners ADD COLUMN inventory_id uuid NOT NULL DEFAULT gen_random_uuid(),
    ADD CONSTRAINT stock_owner_identity UNIQUE(inventory_id);
INSERT INTO commerce.stock_identities(inventory_id,owner_id) SELECT inventory_id,owner_id FROM commerce.stock_owners;
ALTER TABLE commerce.stock_owners ADD CONSTRAINT owner_lifetime FOREIGN KEY(owner_id,inventory_id)
    REFERENCES commerce.stock_identities(owner_id,inventory_id) DEFERRABLE INITIALLY DEFERRED;

-- Orphaned historical documents can be archived, never attached to a future
-- owner reusing this number. Retirement at cutover records no invented stock.
INSERT INTO commerce.stock_identities(inventory_id,owner_id,retired_at)
SELECT gen_random_uuid(),h.owner_id,transaction_timestamp() FROM (
    SELECT owner_id FROM commerce.stock_movements WHERE owner_id IS NOT NULL
    UNION SELECT owner_id FROM commerce.stock_commands
) h WHERE NOT EXISTS (SELECT FROM commerce.stock_owners o WHERE o.owner_id=h.owner_id);

ALTER TABLE commerce.stock_movements ADD COLUMN inventory_id uuid, ADD COLUMN owner_title text;
ALTER TABLE commerce.stock_commands ADD COLUMN inventory_id uuid;
ALTER TABLE commerce.inventory_operation_receipts ADD COLUMN inventory_id uuid;
UPDATE commerce.stock_movements m SET inventory_id=i.inventory_id FROM commerce.stock_identities i WHERE m.owner_id=i.owner_id;
UPDATE commerce.stock_commands c SET inventory_id=i.inventory_id FROM commerce.stock_identities i WHERE c.owner_id=i.owner_id;
UPDATE commerce.inventory_operation_receipts r SET inventory_id=o.inventory_id FROM commerce.stock_owners o
WHERE r.target_id=o.owner_id AND r.action IN ('stock.count','stock.allocate','stock.set_total');
ALTER TABLE commerce.stock_movements ADD CONSTRAINT movement_lifetime FOREIGN KEY(owner_id,inventory_id)
    REFERENCES commerce.stock_identities(owner_id,inventory_id) DEFERRABLE INITIALLY DEFERRED,
    ADD CONSTRAINT movement_owner_pair CHECK ((owner_id IS NULL)=(inventory_id IS NULL));
CREATE INDEX movements_per_identity ON commerce.stock_movements(inventory_id,id DESC);
ALTER TABLE commerce.stock_commands ALTER COLUMN inventory_id SET NOT NULL,
    ADD CONSTRAINT command_lifetime FOREIGN KEY(owner_id,inventory_id)
    REFERENCES commerce.stock_identities(owner_id,inventory_id) DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE commerce.inventory_operation_receipts ADD CONSTRAINT receipt_lifetime FOREIGN KEY(target_id,inventory_id)
    REFERENCES commerce.stock_identities(owner_id,inventory_id) DEFERRABLE INITIALLY DEFERRED;

-- Active rows are registered only by a successful insert, including an
-- upsert that actually inserted. Restoring retired identities cannot revive them.
CREATE FUNCTION commerce.register_stock_identity() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        RAISE EXCEPTION 'inventory identity is immutable' USING ERRCODE='23514';
    ELSIF TG_OP='INSERT' THEN
        INSERT INTO commerce.stock_identities(inventory_id,owner_id) VALUES(NEW.inventory_id,NEW.owner_id);
    ELSE
        UPDATE commerce.stock_identities SET retired_at=transaction_timestamp()
        WHERE inventory_id=OLD.inventory_id AND retired_at IS NULL;
    END IF;
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION commerce.register_stock_identity() FROM PUBLIC;
CREATE TRIGGER register_stock_identity AFTER INSERT OR DELETE OR UPDATE OF inventory_id,owner_id ON commerce.stock_owners
    FOR EACH ROW EXECUTE FUNCTION commerce.register_stock_identity();

CREATE FUNCTION commerce.retire_catalog_stock() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    DELETE FROM commerce.stock_owners WHERE owner_id=OLD.id;
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION commerce.retire_catalog_stock() FROM PUBLIC;
CREATE TRIGGER retire_catalog_stock AFTER DELETE ON commerce.products FOR EACH ROW EXECUTE FUNCTION commerce.retire_catalog_stock();
CREATE TRIGGER retire_catalog_stock AFTER DELETE ON commerce.product_variants FOR EACH ROW EXECUTE FUNCTION commerce.retire_catalog_stock();

CREATE FUNCTION commerce.bind_stock_identity() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF NEW.owner_id IS NULL OR NEW.inventory_id IS NOT NULL THEN RETURN NEW; END IF;
    SELECT o.inventory_id INTO STRICT NEW.inventory_id FROM commerce.stock_owners o WHERE o.owner_id=NEW.owner_id;
    IF TG_TABLE_NAME='stock_movements' THEN
        SELECT n.title INTO NEW.owner_title FROM (
            SELECT p.title FROM commerce.products p WHERE p.id=NEW.owner_id
            UNION ALL SELECT concat_ws(' - ',p.title,nullif(v.title,'')) FROM commerce.product_variants v
            JOIN commerce.products p ON p.id=v.product_id WHERE v.id=NEW.owner_id
        ) n LIMIT 1;
    END IF;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.bind_stock_identity() FROM PUBLIC;
CREATE TRIGGER bind_stock_identity BEFORE INSERT ON commerce.stock_commands FOR EACH ROW EXECUTE FUNCTION commerce.bind_stock_identity();
CREATE TRIGGER bind_stock_identity BEFORE INSERT ON commerce.stock_movements FOR EACH ROW EXECUTE FUNCTION commerce.bind_stock_identity();

-- Tracking is a catalog policy. A tracked item may have no balances yet.
-- Inherited variants share one owner, untracked items have no owner, and a
-- stocked resource without a current offer is never returned by this view.
CREATE VIEW commerce.sale_inventory AS
SELECT s.id AS sale_item_id,s.product_id,s.variant_id,coalesce(s.variant_id,s.product_id) AS concrete_id,
       choice.owner_id,o.inventory_id,choice.backorders
FROM commerce.sale_items s JOIN commerce.products p ON p.id=s.product_id
LEFT JOIN commerce.product_variants v ON v.product_id=s.product_id AND v.id=s.variant_id
CROSS JOIN LATERAL (
    SELECT CASE WHEN v.manage_stock THEN v.id WHEN p.manage_stock THEN p.id END AS owner_id,
           coalesce(CASE WHEN v.manage_stock THEN v.backorders ELSE p.backorders END,'no') AS backorders
) choice
LEFT JOIN commerce.stock_owners o ON o.owner_id=choice.owner_id;
REVOKE ALL ON commerce.stock_identities,commerce.sale_inventory FROM PUBLIC;

-- A hold can lapse without a write. Page snapshots use the first such
-- deadline, while committed writes invalidate previously cached snapshots.
CREATE INDEX stock_hold_deadline ON commerce.stock_holds(expires_at) WHERE expires_at IS NOT NULL;
CREATE TRIGGER cdn_purge AFTER INSERT OR DELETE OR UPDATE ON commerce.stock_owners
FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR DELETE OR UPDATE ON commerce.stock_locations
FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR DELETE OR UPDATE ON commerce.stock_balances
FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR DELETE OR UPDATE ON commerce.stock_holds
FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge AFTER INSERT OR DELETE OR UPDATE ON commerce.catalog_price_tiers
FOR EACH ROW EXECUTE FUNCTION commerce.enqueue_cdn_purge();
