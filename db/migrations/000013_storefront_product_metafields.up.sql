-- Product and variant custom fields the merchant opens to the online store render in themes
-- (custom-data-storefront.md "Native product and variant fields"). Customer fields keep their
-- own rule: single-line text, never a list, shown only to that customer.
ALTER TABLE commerce.native_field_definitions DROP CONSTRAINT native_field_definitions_customer_check;
ALTER TABLE commerce.native_field_definitions ADD CONSTRAINT native_field_definitions_customer_check CHECK (
  ((NOT public_read) OR (owner_type = ANY (ARRAY['customer'::text, 'product'::text, 'variant'::text])))
  AND ((owner_type <> 'customer'::text) OR ((value_type = 'single_line_text_field'::text) AND (NOT is_list))));

-- Storefront pages now show product and variant values, so their documents and definitions join the
-- shop-wide CDN purge like any other catalog write. Customer fields never reach a cached page.
CREATE TRIGGER cdn_purge_catalog_upsert AFTER INSERT OR UPDATE ON commerce.native_metafield_documents
  FOR EACH ROW WHEN (NEW.owner_type = ANY (ARRAY['product'::text, 'variant'::text])) EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge_catalog_delete AFTER DELETE ON commerce.native_metafield_documents
  FOR EACH ROW WHEN (OLD.owner_type = ANY (ARRAY['product'::text, 'variant'::text])) EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge_catalog_upsert AFTER INSERT OR UPDATE ON commerce.native_field_definitions
  FOR EACH ROW WHEN (NEW.owner_type = ANY (ARRAY['product'::text, 'variant'::text])) EXECUTE FUNCTION commerce.enqueue_cdn_purge();
CREATE TRIGGER cdn_purge_catalog_delete AFTER DELETE ON commerce.native_field_definitions
  FOR EACH ROW WHEN (OLD.owner_type = ANY (ARRAY['product'::text, 'variant'::text])) EXECUTE FUNCTION commerce.enqueue_cdn_purge();
