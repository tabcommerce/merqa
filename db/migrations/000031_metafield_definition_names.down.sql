-- previous-release: docs/plan/2026-12-12-opt-integ.md
DROP TRIGGER remove_definition_name_translations ON commerce.native_field_definitions;
DELETE FROM commerce.translation_fields WHERE object_type='metafield_definition';
ALTER TABLE commerce.translation_fields DROP CONSTRAINT translation_fields_check1;
ALTER TABLE commerce.translation_fields ADD CONSTRAINT translation_fields_check1 CHECK (
CASE object_type
    WHEN 'product'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'short_description'::text, 'slug'::text, 'seo_title'::text, 'seo_description'::text]))
    WHEN 'product_variant'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text]))
    WHEN 'merqa_collection'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'slug'::text]))
    WHEN 'page'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'slug'::text]))
    WHEN 'post'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'excerpt'::text, 'slug'::text]))
    WHEN 'menu_item'::text THEN (field = 'title'::text)
    WHEN 'product_option' THEN field='name' WHEN 'product_option_value' THEN field='name' WHEN 'metafield_value' THEN field='label'
    WHEN 'image'::text THEN (field = 'alt'::text)
    ELSE false
END);
