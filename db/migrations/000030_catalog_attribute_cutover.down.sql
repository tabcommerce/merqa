DROP FUNCTION commerce.replace_product_options(bigint,jsonb);
DROP TRIGGER validate_variant_options ON commerce.product_variants;
DROP TRIGGER validate_option_variants ON commerce.product_options;
DROP TRIGGER validate_selected_values ON commerce.variant_option_values;
DROP FUNCTION commerce.validate_variant_options();
DROP TRIGGER remove_option_translations ON commerce.product_options;
DROP TRIGGER remove_option_value_translations ON commerce.product_option_values;
DROP INDEX commerce.product_options_name, commerce.product_options_filter;
ALTER TABLE commerce.products ADD COLUMN attributes jsonb;
ALTER TABLE commerce.product_options ADD COLUMN values jsonb, ALTER COLUMN name DROP NOT NULL, ALTER COLUMN position DROP NOT NULL;
ALTER TABLE commerce.product_variants ADD COLUMN option_values jsonb;
ALTER TABLE commerce.translation_fields DROP CONSTRAINT translation_fields_check1;
DELETE FROM commerce.translation_fields WHERE object_type IN ('product_option','product_option_value','metafield_value');
ALTER TABLE commerce.translation_fields ADD CONSTRAINT translation_fields_check1 CHECK (
CASE object_type
    WHEN 'product'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'short_description'::text, 'slug'::text, 'seo_title'::text, 'seo_description'::text]))
    WHEN 'product_variant'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text]))
    WHEN 'merqa_collection'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'slug'::text]))
    WHEN 'page'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'slug'::text]))
    WHEN 'post'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'excerpt'::text, 'slug'::text]))
    WHEN 'menu_item'::text THEN (field = 'title'::text)
    WHEN 'attribute_term'::text THEN (field = 'title'::text)
    WHEN 'image'::text THEN (field = 'alt'::text)
    ELSE false
END);
CREATE OR REPLACE FUNCTION commerce.cleanup_child_translations() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog'
    AS $$
BEGIN
 IF TG_TABLE_NAME = 'menus' THEN
   DELETE FROM commerce.translation_fields t WHERE t.object_type='menu_item' AND t.object_id IN (
     SELECT commerce.translation_child_id(OLD.id,removed.child_key) FROM (
       SELECT i->>'key' AS child_key FROM commerce.translation_menu_items(OLD.items) i
       EXCEPT SELECT i->>'key' FROM commerce.translation_menu_items(NEW.items) i
     ) removed);
 ELSE
   DELETE FROM commerce.translation_fields t WHERE t.object_type='attribute_term' AND t.object_id IN (
     SELECT commerce.translation_child_id(OLD.id,removed.value) FROM (
       SELECT value FROM jsonb_array_elements_text(OLD.values)
       EXCEPT SELECT value FROM jsonb_array_elements_text(NEW.values)
     ) removed);
 END IF;
 RETURN NULL;
END;
$$;
CREATE TRIGGER remove_option_value_translations AFTER DELETE OR UPDATE OF "values" ON commerce.product_options FOR EACH ROW EXECUTE FUNCTION commerce.cleanup_child_translations();
