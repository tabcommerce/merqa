ALTER TABLE commerce.translation_fields DROP CONSTRAINT translation_fields_check1,
    ADD CONSTRAINT translation_fields_check1 CHECK (
CASE object_type
    WHEN 'product'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'short_description'::text, 'slug'::text, 'seo_title'::text, 'seo_description'::text]))
    WHEN 'product_variant'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text]))
    WHEN 'merqa_collection'::text THEN (field = ANY (ARRAY['title'::text, 'description'::text, 'slug'::text]))
    WHEN 'page'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'slug'::text]))
    WHEN 'post'::text THEN (field = ANY (ARRAY['title'::text, 'content'::text, 'excerpt'::text, 'slug'::text]))
    WHEN 'menu_item'::text THEN (field = 'title'::text)
    WHEN 'product_option'::text THEN (field = 'name'::text)
    WHEN 'product_option_value'::text THEN (field = 'name'::text)
    WHEN 'metafield_value'::text THEN (field = 'label'::text)
    WHEN 'metafield_definition'::text THEN (field = 'name'::text)
    WHEN 'image'::text THEN (field = 'alt'::text)
    WHEN 'checkout' THEN object_id = 1 AND market_id = '' AND locale <> ''
        AND (field ~ '^(checkout|order_received)[.][a-zA-Z0-9_.]+$' OR field = 'privacy.checkout_notice')
    ELSE false
END);
