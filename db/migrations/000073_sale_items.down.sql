ALTER TABLE commerce.catalog_prices ADD COLUMN concrete_id bigint;
UPDATE commerce.catalog_prices p SET concrete_id=coalesce(s.variant_id,s.product_id)
FROM commerce.sale_items s WHERE s.id=p.sale_item_id;
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE commerce.catalog_prices
    DROP COLUMN sale_item_id,
    ALTER COLUMN concrete_id SET NOT NULL,
    ADD CHECK (concrete_id>0),
    ADD PRIMARY KEY (catalog_id,concrete_id);
DROP TRIGGER create_sale_item ON commerce.products;
DROP TRIGGER create_sale_item ON commerce.product_variants;
DROP FUNCTION commerce.create_sale_item();
DROP TABLE commerce.sale_items;
ALTER TABLE commerce.product_variants DROP CONSTRAINT variants_parent_id;
ALTER TABLE commerce.products DROP CONSTRAINT products_id_kind;
