DROP TABLE commerce.catalog_price_receipts;
DELETE FROM commerce.catalog_prices WHERE price IS NULL AND compare_at_price IS NULL AND quantity_prices='[]';
ALTER TABLE commerce.catalog_prices DROP COLUMN price_version,
 ADD CONSTRAINT catalog_prices_check CHECK (price IS NOT NULL OR compare_at_price IS NOT NULL OR quantity_prices<>'[]');
