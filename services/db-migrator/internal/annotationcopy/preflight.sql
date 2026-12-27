SELECT (SELECT count(*)=1 AND bool_and(version=71 AND NOT dirty) FROM public.schema_migrations)
 AND EXISTS (SELECT FROM public.store_identity WHERE store_id::text=$1 AND rekey_from IS NULL)
 AND to_regclass('commerce.product_media') IS NULL
 AND to_regprocedure('commerce.product_images(bigint)') IS NULL
 AND to_regclass('commerce.sale_items') IS NULL
 AND to_regclass('commerce.option_swatches') IS NOT NULL
 AND to_regclass('commerce.order_returns_replacement') IS NOT NULL
 AND to_regclass('public.theme_revision_placements') IS NOT NULL
 AND to_regclass('commerce.analytics_conversions') IS NOT NULL
 AND to_regprocedure('commerce.link_order_profile()') IS NOT NULL
 AND to_regprocedure('commerce.convert_draft_fields()') IS NOT NULL
 AND to_regprocedure('commerce.check_purchase_location(bigint,bigint,bigint)') IS NOT NULL
 AND NOT EXISTS (
   SELECT FROM (VALUES
    ('products','images','jsonb'),('product_variants','image','jsonb'),
    ('product_brands','image','jsonb'),('collections','image','jsonb'),('content_entries','image','jsonb'),
    ('orders','archived','boolean'),('orders','tags','text[]'),('orders','guest_checkout','boolean'),
    ('orders','business_purchase','jsonb'),('order_lines','customization','jsonb'),
    ('native_field_definitions','copy_to_order','boolean'),('company_records','purchasing','jsonb'),
    ('native_metafield_documents','owner_key','text')
   ) wanted(tbl,col,typ)
   WHERE NOT EXISTS (
    SELECT FROM pg_attribute WHERE attrelid=to_regclass('commerce.'||wanted.tbl)
    AND attname=wanted.col AND atttypid=to_regtype(wanted.typ) AND NOT attisdropped
   )
 )
 AND NOT EXISTS (SELECT FROM commerce.products WHERE images IS NOT NULL AND jsonb_typeof(images)<>'array')
 AND NOT EXISTS (SELECT FROM pg_attribute WHERE attname='image_id' AND NOT attisdropped
     AND attrelid IN ('commerce.product_variants'::regclass,'commerce.product_brands'::regclass,
       'commerce.collections'::regclass,'commerce.content_entries'::regclass))
