DROP TRIGGER refresh_filter_document ON commerce.native_metafield_documents;
DROP TRIGGER refresh_filter_definition ON commerce.native_field_definitions;
DROP FUNCTION commerce.refresh_metafield_filter_values();
DROP FUNCTION commerce.rebuild_metafield_filter_values(bigint,text,bigint);
DROP TABLE commerce.metafield_filter_values;
ALTER TABLE commerce.native_field_definitions DROP COLUMN filterable, DROP COLUMN position;
-- Rows using newly supported variant types cannot be represented in the prior schema.
DELETE FROM commerce.native_field_definitions WHERE owner_type='variant' AND
  (value_type IN ('boolean','number_decimal','number_integer') OR (is_list AND value_type='single_line_text_field'));
ALTER TABLE commerce.native_field_definitions
 DROP CONSTRAINT native_field_definitions_check,
 DROP CONSTRAINT native_field_definitions_value_type_check,
 ADD CONSTRAINT native_field_definitions_check CHECK (NOT is_list OR value_type LIKE '%\_reference'
   OR (owner_type='product' AND value_type='single_line_text_field')),
 ADD CONSTRAINT native_field_definitions_value_type_check CHECK ((owner_type='product' AND value_type IN ('date','boolean','number_decimal','number_integer'))
   OR value_type IN ('single_line_text_field','page_reference','article_reference','product_reference','variant_reference'));
