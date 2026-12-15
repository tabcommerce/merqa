-- name: FeedCatalogPolicy :one
-- Pin market and catalog policy to the native product reader's snapshot. A store whose Admin never
-- read or wrote catalogs has no settings row yet: that is no catalogs, as for every other reader.
SELECT m.version AS market_version, m.markets,
       coalesce(s.version,'00000000-0000-0000-0000-000000000000'::uuid)::uuid AS catalog_version,
       coalesce(s.catalogs,'[]'::jsonb)::jsonb AS catalogs,
       coalesce((SELECT jsonb_object_agg(items.catalog_id,items.prices) FROM (
                 SELECT p.catalog_id,jsonb_object_agg(p.concrete_id,jsonb_build_object('price',p.price,'compare_at_price',p.compare_at_price,'tiers',p.quantity_prices)) AS prices
                 FROM commerce.catalog_prices p WHERE p.concrete_id=ANY(sqlc.arg(concrete_ids)::bigint[]) GROUP BY p.catalog_id) items),'{}')::jsonb AS item_prices
FROM store_markets m LEFT JOIN commerce.catalog_settings s ON true
;

-- name: FeedCatalogPage :many
-- The shop's money defaults as for every other reader: a settings row that names no currency is USD,
-- one that names no decimal places has two. The row itself is the generation fence (FeedGenerationScope).
-- A product or variant saved without a stock status is in stock, as the listing and the Admin read it.
WITH owners AS (
 SELECT p.id, p.id AS product_id, false AS variant FROM commerce.products p
 WHERE p.id > @after_id
 UNION ALL
 SELECT v.id,v.product_id,true FROM commerce.product_variants v
 WHERE v.id > @after_id AND v.status='publish'
 ORDER BY id LIMIT 128
), items AS (
 SELECT o.id AS entity_id,o.variant,p.id AS parent_id,
 jsonb_build_object('metadata',p.metadata,'global_unique_id',p.metadata->>'global_unique_id',
 'metafields',coalesce(attr_meta.parent_meta,'[]'::jsonb),
 'hide_out_of_stock',ss.checkout_settings->'hide_out_of_stock',
 'sale_price_dates_from',p.metadata->>'sale_price_dates_from','sale_price_dates_to',p.metadata->>'sale_price_dates_to',
 'kind','product','status',CASE WHEN p.status='active' AND p.online_store THEN 'publish' ELSE 'hidden' END,
 'title',p.title,'slug',p.slug,'description',p.description,'excerpt',p.short_description,
 'sku',p.sku,'stock_status',coalesce(p.stock_status,'instock'),'price',trim_scale(coalesce(p.sale_price,p.regular_price))::text,
 'regular_price',trim_scale(p.regular_price)::text,'sale_price',trim_scale(p.sale_price)::text,
 'shortcodes','[]'::jsonb,'media',coalesce(images.parent_images,'[]'::jsonb),'terms',jsonb_build_array(jsonb_build_object('taxonomy','product_type','slug',p.product_kind)) || coalesce(terms.list,'[]'),
 'shop',jsonb_build_object('currency',coalesce(ss.currency,'USD'),'currency_decimals',coalesce(ss.price_decimals,2))) AS parent,
 jsonb_build_object('metadata',v.metadata,'global_unique_id',v.metadata->>'global_unique_id',
 'sale_price_dates_from',v.metadata->>'sale_price_dates_from','sale_price_dates_to',v.metadata->>'sale_price_dates_to',
 'options',coalesce(variant_opts.options,'[]'::jsonb),'metafields',coalesce(attr_meta.variant_meta,'[]'::jsonb),
 'kind','product_variation','parent',p.id::text,'title',v.title,'sku',v.sku,
 'regular_price',trim_scale(v.regular_price)::text,'sale_price',trim_scale(v.sale_price)::text,
 'price',trim_scale(coalesce(v.sale_price,v.regular_price))::text,'stock_status',coalesce(v.stock_status,'instock'),
 'media',coalesce(images.variant_images,'[]'::jsonb)) AS variation
 FROM owners o JOIN commerce.products p ON p.id=o.product_id
 JOIN commerce.store_settings ss ON ss.id=1
 LEFT JOIN commerce.product_variants v ON o.variant AND v.id=o.id
 LEFT JOIN LATERAL (
 SELECT jsonb_agg(jsonb_build_object('option_id',o2.id,'value_id',x.id,'name',o2.name,'value',x.name)
                  ORDER BY o2.position,o2.id) AS options
 FROM commerce.variant_option_values s
 JOIN commerce.product_options o2 ON o2.id=s.option_id
 JOIN commerce.product_option_values x ON x.id=s.option_value_id
 WHERE o.variant AND s.variant_id=v.id
 ) variant_opts ON true
 LEFT JOIN LATERAL (
 SELECT jsonb_agg(attrs.doc ORDER BY attrs.position,attrs.id) FILTER (WHERE attrs.owner_type='product') AS parent_meta,
        jsonb_agg(attrs.doc ORDER BY attrs.position,attrs.id) FILTER (WHERE attrs.owner_type='variant') AS variant_meta
 FROM (
   SELECT d.owner_type,d.position,d.id,jsonb_build_object('key',d.key,'name',d.name,'is_list',d.is_list,
          'values',jsonb_agg(jsonb_build_object('value',elem.val,'label_id',commerce.translation_child_id(d.id,elem.val #>> '{}'))
                             ORDER BY elem.pos)) AS doc
   FROM commerce.native_field_definitions d
   JOIN commerce.native_metafield_documents m ON m.source_id=(SELECT store_id FROM public.store_identity)
    AND m.owner_type=d.owner_type AND ((m.owner_type='product' AND m.owner_id=p.id)
      OR (o.variant AND m.owner_type='variant' AND m.owner_id=v.id))
   CROSS JOIN LATERAL (SELECT m.values_json -> d.namespace -> d.key AS raw) field_data
   CROSS JOIN LATERAL jsonb_array_elements(CASE jsonb_typeof(field_data.raw)
     WHEN 'array' THEN field_data.raw WHEN 'string' THEN jsonb_build_array(field_data.raw) ELSE '[]'::jsonb END)
     WITH ORDINALITY AS elem(val,pos)
   WHERE d.external_app_id IS NULL AND d.public_read AND d.owner_type IN ('product','variant')
     AND d.value_type='single_line_text_field' AND jsonb_typeof(elem.val)='string' AND (elem.val #>> '{}') ~ '[^[:space:]]'
   GROUP BY d.id
 ) attrs
 ) attr_meta ON true
 LEFT JOIN LATERAL (
 SELECT jsonb_agg(resolved.doc ORDER BY refs.pos) FILTER (WHERE NOT refs.variant) AS parent_images,
        jsonb_agg(resolved.doc ORDER BY refs.pos) FILTER (WHERE refs.variant) AS variant_images
 FROM (
     SELECT false AS variant,ref,pos FROM jsonb_array_elements(CASE WHEN jsonb_typeof(p.images)='array' THEN p.images ELSE '[]'::jsonb END) WITH ORDINALITY AS img(ref,pos)
     UNION ALL SELECT true,v.image,1 WHERE v.image IS NOT NULL
 ) refs
 LEFT JOIN commerce.media_files f ON f.id=CASE WHEN pg_input_is_valid(refs.ref->>'id','bigint') THEN (refs.ref->>'id')::bigint END
 CROSS JOIN LATERAL (
     SELECT CASE WHEN refs.ref ? 'id' THEN jsonb_build_object('src',f.url) ELSE refs.ref END AS doc
 ) resolved
 WHERE NOT (refs.ref ? 'id') OR f.url IS NOT NULL
 ) images ON true
 LEFT JOIN LATERAL (
 SELECT jsonb_agg(t.term) AS list FROM (
 SELECT jsonb_build_object('taxonomy','product_brand','name',b.name) AS term FROM commerce.product_brand_links l
 JOIN commerce.product_brands b ON b.id=l.brand_id WHERE l.product_id=p.id
 ) t
 ) terms ON true
)
SELECT entity_id,CASE WHEN variant THEN 'variation' ELSE 'product' END::text AS entity_type,
 (CASE WHEN variant THEN parent || variation ELSE parent END)::jsonb AS doc,parent::jsonb AS parent_doc,
 transaction_timestamp()::timestamptz AS issued_at
FROM items ORDER BY entity_id;

-- name: FeedPageTranslations :many
SELECT DISTINCT ON (object_type,object_id,field) object_type,object_id,field,value FROM commerce.translation_fields
WHERE source_id = @source_id AND (
 (object_type='product' AND object_id=ANY(@ids::bigint[]))
 OR (object_type='product_option_value' AND object_id=ANY(@option_value_ids::bigint[]))
 OR (object_type='metafield_value' AND object_id=ANY(@metafield_value_ids::bigint[])))
 AND market_id IN ('',@market_id::text) AND locale IN ('',@locale::text) AND value<>''
ORDER BY object_type,object_id,field,(locale<>'') DESC,(market_id<>'') DESC;
