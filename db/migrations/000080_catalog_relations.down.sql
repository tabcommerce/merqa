DROP TRIGGER keep_sale_item ON commerce.sale_items;
DROP FUNCTION commerce.keep_sale_item();
ALTER TABLE commerce.company_records DROP COLUMN purchasing_catalog;
ALTER TABLE commerce.catalog_settings ADD COLUMN catalogs jsonb DEFAULT '[]' NOT NULL
 CONSTRAINT catalog_settings_catalogs_check CHECK(jsonb_typeof(catalogs)='array' AND jsonb_array_length(catalogs)<=100);
UPDATE commerce.catalog_settings SET catalogs=commerce.catalog_document();
DROP TRIGGER check_catalog_price ON commerce.catalog_prices;
ALTER TABLE commerce.catalog_prices ADD COLUMN price text CHECK(price ~ '^[0-9]{1,12}(\.[0-9]{1,4})?$'),
 ADD COLUMN compare_at_price text CHECK(compare_at_price ~ '^[0-9]{1,12}(\.[0-9]{1,4})?$'),
 ADD COLUMN quantity_prices jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(quantity_prices)='array' AND jsonb_array_length(quantity_prices)<=20),
 ADD COLUMN singleton boolean NOT NULL DEFAULT true CHECK(singleton),
 ADD CONSTRAINT catalog_prices_store_id_origin_key_fkey FOREIGN KEY(singleton) REFERENCES commerce.catalog_settings(singleton) ON DELETE CASCADE,
 DROP CONSTRAINT catalog_prices_catalog_id_fkey;
UPDATE commerce.catalog_prices p SET price=v.price,compare_at_price=v.compare_at_price,quantity_prices=v.quantity_prices
 FROM commerce.catalog_price_values v WHERE p.catalog_id=v.catalog_id AND p.sale_item_id=v.sale_item_id;
SET CONSTRAINTS ALL IMMEDIATE;
DROP VIEW commerce.catalog_price_values;
DROP TABLE commerce.catalog_price_tiers;
DROP FUNCTION commerce.check_catalog_tiers();
ALTER TABLE commerce.catalog_prices DROP COLUMN price_minor,DROP COLUMN compare_at_minor;
DROP FUNCTION commerce.catalog_minor(text,integer),commerce.catalog_document(),commerce.replace_catalogs(jsonb);
DROP TABLE commerce.catalog_markets,commerce.catalog_exclusions,commerce.catalog_products,commerce.catalogs;
DROP FUNCTION commerce.fixed_catalog_currency();
