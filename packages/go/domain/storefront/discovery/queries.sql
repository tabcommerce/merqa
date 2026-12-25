-- name: Budget :exec
SET LOCAL statement_timeout = '1s';

-- name: Settings :one
SELECT coalesce((SELECT s.checkout_settings->'discovery'->'filters' FROM commerce.store_settings s),
 '[{"key":"availability"},{"key":"price"}]')::jsonb AS filters,
 coalesce((SELECT m->'languages'->>0 FROM public.store_markets s CROSS JOIN LATERAL jsonb_array_elements(s.markets) m
           WHERE m->>'primary'='true' LIMIT 1),'en_US')::text AS source_locale,
 EXISTS(SELECT FROM commerce.catalog_settings WHERE catalogs <> '[]'::jsonb)::boolean AS catalogs;

-- name: Sources :many
SELECT ('metafield:'||d.owner_type||':'||d.namespace||'.'||d.key)::text AS source_key,
 d.name,d.value_type,d.id FROM commerce.native_field_definitions d
 WHERE d.public_read AND d.filterable AND ('metafield:'||d.owner_type||':'||d.namespace||'.'||d.key)=ANY(@keys::text[])
UNION ALL
SELECT DISTINCT ON (lower(o.name)) 'option:'||lower(o.name),o.name,'option',o.id
 FROM commerce.product_options o WHERE ('option:'||lower(o.name))=ANY(@keys);

-- name: Candidates :many
WITH needle AS MATERIALIZED (
    SELECT lower(btrim(regexp_replace(sqlc.arg(search)::text, '[[:space:]]+', ' ', 'g'))) AS term,
           CASE WHEN sqlc.arg(market_id)::text = '' AND sqlc.arg(locale)::text = '' THEN ARRAY['']
                ELSE commerce.translation_locales(sqlc.arg(market_id)::text, sqlc.arg(locale)::text) END AS locales
), found AS MATERIALIZED (
    SELECT DISTINCT s.product_id FROM commerce.translation_search_texts s CROSS JOIN needle n
    WHERE n.term <> '' AND s.market_id IN ('', sqlc.arg(market_id)::text) AND s.locale = ANY(n.locales)
      -- Match literal prefixes at word boundaries and at each newline-delimited SKU.
      AND ((@prefix::boolean AND (
               starts_with(s.title_lower, n.term) OR strpos(s.title_lower, ' ' || n.term) > 0
            OR starts_with(s.sku_lower, n.term) OR strpos(s.sku_lower, E'\n' || n.term) > 0))
        OR (NOT @prefix AND (strpos(s.title_lower, n.term) > 0 OR strpos(s.summary_lower, n.term) > 0
            OR strpos(s.sku_lower, n.term) > 0)))
)
 SELECT p.id
    FROM commerce.products p
    LEFT JOIN commerce.collection_products cp ON cp.product_id = p.id
         AND cp.collection_id = sqlc.arg(collection_id)::bigint
    WHERE p.status = 'active' AND COALESCE(p.online_store, true)
      AND (sqlc.arg(collection_id)::bigint = 0 OR cp.product_id IS NOT NULL)
      AND (cardinality(sqlc.arg(only_ids)::bigint[]) = 0 OR p.id = ANY(sqlc.arg(only_ids)::bigint[]))
      AND (sqlc.arg(search)::text = '' OR p.id IN (SELECT f.product_id FROM found f))
      AND (p.product_kind <> 'variable' OR EXISTS (SELECT FROM commerce.product_variants v WHERE v.product_id=p.id AND v.status='publish'))
ORDER BY CASE WHEN sqlc.arg(sort)::text IN ('','manual') THEN position END NULLS LAST,
         CASE WHEN sqlc.arg(sort)::text = 'title-ascending' THEN title END,
         CASE WHEN sqlc.arg(sort)::text = 'title-descending' THEN title END DESC,
         CASE WHEN sqlc.arg(sort)::text = 'price-ascending' THEN CASE WHEN p.product_kind='variable' THEN (SELECT min(least(v.sale_price,v.regular_price)) FROM commerce.product_variants v WHERE v.product_id=p.id AND v.status='publish') ELSE least(p.sale_price,p.regular_price) END END,
         CASE WHEN sqlc.arg(sort)::text = 'price-descending' THEN CASE WHEN p.product_kind='variable' THEN (SELECT min(least(v.sale_price,v.regular_price)) FROM commerce.product_variants v WHERE v.product_id=p.id AND v.status='publish') ELSE least(p.sale_price,p.regular_price) END END DESC NULLS LAST,
         CASE WHEN sqlc.arg(sort)::text = 'created-ascending' THEN created_at END,
         CASE WHEN sqlc.arg(sort)::text IN ('created-descending', 'best-selling') THEN created_at END DESC,
         coalesce(p.featured,false) DESC, p.id
LIMIT @window_size::int;

-- name: Offers :many
WITH balances AS (
 SELECT b.owner_id,sum(b.quantity) AS qty FROM commerce.stock_balances b
 JOIN commerce.stock_locations sl USING(location_id) WHERE sl.active AND sl.fulfills_online GROUP BY b.owner_id
), holds AS (
 SELECT h.owner_id,sum(h.quantity) AS qty FROM commerce.stock_holds h WHERE h.expires_at>now() GROUP BY h.owner_id
)
SELECT p.id AS product_id, coalesce(v.id,0)::bigint AS variant_id,
 coalesce((CASE WHEN v.id IS NULL THEN least(p.regular_price,p.sale_price) ELSE least(v.regular_price,v.sale_price) END)::text,'')::text AS amount,
 CASE WHEN @track::boolean AND (coalesce(v.manage_stock,false) OR coalesce(p.manage_stock,false))
 THEN coalesce(CASE WHEN v.manage_stock THEN v.backorders ELSE p.backorders END,'no') <> 'no' OR coalesce(b.qty,0)>coalesce(h.qty,0)
 ELSE coalesce(v.stock_status,p.stock_status,'instock')<>'outofstock' END::boolean AS available,
 CASE WHEN coalesce(p.tax_status,'taxable')='taxable' THEN coalesce(p.tax_class,'') ELSE '-' END::text AS tax_class
FROM commerce.products p LEFT JOIN commerce.product_variants v ON p.product_kind='variable' AND v.product_id=p.id AND v.status='publish'
LEFT JOIN balances b ON b.owner_id=CASE WHEN v.manage_stock THEN v.id ELSE p.id END
LEFT JOIN holds h ON h.owner_id=CASE WHEN v.manage_stock THEN v.id ELSE p.id END
WHERE p.id=ANY(@ids::bigint[]) AND (p.product_kind<>'variable' OR v.id IS NOT NULL);

-- name: Choices :many
SELECT x.variant_id,o.id AS option_id, o.name AS option_name, v.id AS value_id, v.name AS value_name
FROM commerce.product_options o JOIN commerce.variant_option_values x ON x.option_id=o.id
JOIN commerce.product_option_values v ON v.id=x.option_value_id
WHERE o.product_id=ANY(@ids::bigint[]) AND lower(o.name)=ANY(@names::text[]);

-- name: Fields :many
SELECT f.product_id,f.variant_id,f.definition_id,f.value_text
FROM commerce.metafield_filter_values f
WHERE f.product_id=ANY(@ids::bigint[]) AND f.definition_id=ANY(@defs::bigint[]);

-- name: Terms :many
SELECT l.product_id,'tag'::text AS kind,t.slug::text AS slug,t.name::text AS label
FROM commerce.product_tag_links l JOIN commerce.product_tags t ON t.id=l.tag_id WHERE l.product_id=ANY(@ids::bigint[])
UNION ALL
SELECT l.product_id,'brand',b.slug,b.name FROM commerce.product_brand_links l JOIN commerce.product_brands b ON b.id=l.brand_id WHERE l.product_id=ANY(@ids);

-- name: Labels :many
WITH chain AS MATERIALIZED (SELECT commerce.translation_locales(@market_id::text,@locale::text) AS locales),
requested AS (
 SELECT unnest(@kinds::text[]) AS kind,unnest(@ids::bigint[]) AS id,unnest(@raw_values::text[]) AS raw
)
SELECT DISTINCT ON (r.kind,r.id,r.raw) r.kind::text AS kind,r.id::bigint AS id,r.raw::text AS raw,t.value
FROM requested r CROSS JOIN chain c JOIN commerce.translation_fields t ON t.object_type=r.kind
AND t.object_id=CASE WHEN r.kind='metafield_value' THEN commerce.translation_child_id(r.id,r.raw) ELSE r.id END
AND t.field=CASE WHEN r.kind='metafield_value' THEN 'label' ELSE 'name' END AND t.market_id IN ('',@market_id) AND t.locale=ANY(c.locales) AND t.value<>''
ORDER BY r.kind,r.id,r.raw,array_position(c.locales,t.locale),(t.market_id<>'') DESC;

-- name: PublicCatalogMetafields :many
-- One page of products' and variants' values for the fields the merchant opened to the online
-- store, in one round trip. Other fields, and owners without a value, stay in the database.
SELECT f.id, f.name, (f.position IS NOT NULL)::boolean AS positioned, d.owner_type::text AS owner_type, d.owner_id::bigint AS owner_id, f.namespace::text AS namespace, f.key::text AS key,
       f.value_type::text AS value_type, f.is_list::boolean AS is_list, (d.values_json -> f.namespace -> f.key)::jsonb AS value
FROM commerce.native_metafield_documents d
JOIN commerce.native_field_definitions f ON f.owner_type = d.owner_type AND f.public_read
WHERE d.source_id=(SELECT store_id FROM public.store_identity) AND ((d.owner_type = 'product' AND d.owner_id = ANY(@products::bigint[]))
    OR (d.owner_type = 'variant' AND d.owner_id = ANY(@variants::bigint[])))
  AND d.values_json -> f.namespace -> f.key IS NOT NULL
ORDER BY d.owner_type, d.owner_id, f.position NULLS LAST, f.id;

-- name: ProductOptions :many
SELECT o.product_id,o.id AS option_id,o.name AS option_name,x.id AS value_id,x.name AS value_name,
 coalesce(s.color,'')::text AS swatch_hex, coalesce(s.image,'')::text AS swatch_image
FROM commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id
LEFT JOIN commerce.option_swatches s ON s.value_id=x.id
WHERE o.product_id=ANY(@ids::bigint[]);

-- name: SelectedChoices :many
SELECT x.variant_id,o.id AS option_id, o.name AS option_name, v.id AS value_id, v.name AS value_name
FROM commerce.variant_option_values x JOIN commerce.product_options o ON o.id=x.option_id
JOIN commerce.product_option_values v ON v.id=x.option_value_id
WHERE x.variant_id=ANY(@ids::bigint[]) ORDER BY x.variant_id,o.position,o.id;

-- name: ProductNames :many
-- A product's own title beside the one this language reads, '' without a translation.
WITH chain AS MATERIALIZED (SELECT commerce.translation_locales(@market_id::text,@locale::text) AS locales)
SELECT p.id, p.title::text AS title, coalesce((SELECT t.value FROM commerce.translation_fields t
  WHERE t.object_type='product' AND t.object_id=p.id AND t.field='title' AND t.market_id IN ('',@market_id) AND t.locale=ANY(chain.locales) AND t.value<>''
  ORDER BY array_position(chain.locales,t.locale),(t.market_id<>'') DESC LIMIT 1),'')::text AS shown
FROM commerce.products p CROSS JOIN chain WHERE p.id=ANY(@ids::bigint[]);
