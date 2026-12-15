DROP TRIGGER cdn_purge_catalog_delete ON commerce.native_field_definitions;
DROP TRIGGER cdn_purge_catalog_upsert ON commerce.native_field_definitions;
DROP TRIGGER cdn_purge_catalog_delete ON commerce.native_metafield_documents;
DROP TRIGGER cdn_purge_catalog_upsert ON commerce.native_metafield_documents;

-- The previous release kept every non-customer field private.
UPDATE commerce.native_field_definitions SET public_read = false WHERE public_read AND owner_type <> 'customer';
ALTER TABLE commerce.native_field_definitions DROP CONSTRAINT native_field_definitions_customer_check;
ALTER TABLE commerce.native_field_definitions ADD CONSTRAINT native_field_definitions_customer_check CHECK (
  ((NOT public_read) OR (owner_type = 'customer'::text))
  AND ((owner_type <> 'customer'::text) OR ((value_type = 'single_line_text_field'::text) AND (NOT is_list))));
