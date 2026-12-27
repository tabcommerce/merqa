CREATE TABLE commerce.digital_offers (
 product_id bigint NOT NULL REFERENCES commerce.products(id) ON DELETE CASCADE,
 variant_id bigint NOT NULL DEFAULT 0 CHECK(variant_id>=0),
 files uuid[] NOT NULL CHECK(cardinality(files) BETWEEN 0 AND 20),
 override_files boolean NOT NULL DEFAULT false,
 max_downloads integer NOT NULL DEFAULT 0 CHECK(max_downloads>=0),
 lifetime_days integer NOT NULL DEFAULT 0 CHECK(lifetime_days BETWEEN 0 AND 36500),
 multiple boolean NOT NULL DEFAULT false,
 acknowledgement text NOT NULL DEFAULT '' CHECK(length(acknowledgement)<=500),
 PRIMARY KEY(product_id,variant_id)
);
INSERT INTO commerce.digital_offers(product_id,variant_id,files,override_files,max_downloads,lifetime_days,multiple,acknowledgement)
SELECT product_id,variant_id,files,override_files,max_downloads,lifetime_days,multiple,acknowledgement
FROM commerce.digital_assignments;

DROP VIEW commerce.digital_delivery, commerce.digital_assignments;
DROP TRIGGER clear_digital_default ON commerce.products;
DROP FUNCTION commerce.clear_digital_default();
DROP TABLE commerce.digital_item_files, commerce.digital_product_files;
DROP TABLE commerce.digital_item_offers, commerce.digital_product_offers;
ALTER TABLE commerce.digital_files DROP CONSTRAINT digital_files_id_state;
ALTER TABLE commerce.sale_items DROP CONSTRAINT sale_items_id_variant;
