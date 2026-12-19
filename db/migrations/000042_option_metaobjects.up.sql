ALTER TABLE commerce.product_option_values
    ADD COLUMN metaobject_id bigint REFERENCES commerce.metaobject_entries(id) ON DELETE SET NULL;
CREATE INDEX product_option_values_metaobject_idx ON commerce.product_option_values(metaobject_id)
    WHERE metaobject_id IS NOT NULL;
