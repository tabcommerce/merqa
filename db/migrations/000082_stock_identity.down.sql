-- Downgrade would combine unrelated histories sharing a public number.
DO $$
BEGIN
    IF EXISTS (SELECT FROM commerce.stock_identities GROUP BY owner_id HAVING count(*)>1) THEN
        RAISE EXCEPTION 'cannot merge different inventory lifetimes';
    END IF;
END $$;
DROP VIEW commerce.sale_inventory;
DROP TRIGGER bind_stock_identity ON commerce.stock_movements;
DROP TRIGGER bind_stock_identity ON commerce.stock_commands;
DROP FUNCTION commerce.bind_stock_identity();
DROP TRIGGER retire_catalog_stock ON commerce.products;
DROP TRIGGER retire_catalog_stock ON commerce.product_variants;
DROP FUNCTION commerce.retire_catalog_stock();
DROP TRIGGER register_stock_identity ON commerce.stock_owners;
DROP FUNCTION commerce.register_stock_identity();
ALTER TABLE commerce.inventory_operation_receipts DROP COLUMN inventory_id;
ALTER TABLE commerce.stock_commands DROP COLUMN inventory_id;
ALTER TABLE commerce.stock_movements DROP COLUMN inventory_id,DROP COLUMN owner_title;
ALTER TABLE commerce.stock_owners DROP COLUMN inventory_id;
DROP TABLE commerce.stock_identities;
DROP INDEX commerce.stock_hold_deadline;
DROP TRIGGER cdn_purge ON commerce.stock_owners;
DROP TRIGGER cdn_purge ON commerce.stock_locations;
DROP TRIGGER cdn_purge ON commerce.stock_balances;
DROP TRIGGER cdn_purge ON commerce.stock_holds;
DROP TRIGGER cdn_purge ON commerce.catalog_price_tiers;
