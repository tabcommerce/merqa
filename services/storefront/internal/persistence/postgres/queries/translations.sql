-- name: ProjectTranslationFields :many
WITH chain AS MATERIALIZED (SELECT commerce.translation_locales(@market_id::text,@locale::text) AS locales)
SELECT DISTINCT ON (object_id,field) object_id, field, value
FROM commerce.translation_fields CROSS JOIN chain
WHERE object_type = @object_type AND object_id=ANY(@column_2::bigint[])
  AND market_id IN ('',@market_id) AND locale=ANY(chain.locales) AND value<>''
  AND (field NOT IN ('seo_title','seo_description') OR locale = @locale)
ORDER BY object_id,field,array_position(chain.locales,locale),(market_id<>'') DESC;

-- name: FindTranslatedSlug :one
WITH chain AS MATERIALIZED (SELECT commerce.translation_locales(@market_id::text,@locale::text) AS locales)
SELECT t.object_id FROM commerce.translation_fields t CROSS JOIN chain
WHERE t.object_type = CASE WHEN @object_type::text IN ('blog','article') THEN 'post' ELSE @object_type END
  AND (@object_type NOT IN ('blog','article') OR EXISTS (
    SELECT FROM commerce.content_entries e WHERE e.id=t.object_id AND e.kind = @object_type AND e.status='publish'
  ))
  AND t.field='slug' AND t.value = @value AND t.value<>''
  AND t.market_id IN ('',@market_id) AND t.locale=ANY(chain.locales)
  AND NOT EXISTS (SELECT 1 FROM commerce.translation_fields more
    WHERE more.object_type=t.object_type AND more.object_id=t.object_id
      AND more.field='slug' AND more.value<>'' AND more.market_id IN ('',@market_id) AND more.locale=ANY(chain.locales)
      AND (array_position(chain.locales,more.locale),more.market_id='') < (array_position(chain.locales,t.locale),t.market_id=''))
ORDER BY t.object_id LIMIT 1;

-- name: CatalogAlternateSlugs :many
WITH requested AS (
    SELECT unnest(@markets::text[]) AS market_id, unnest(@locales::text[]) AS locale
    WHERE cardinality(@markets::text[]) = cardinality(@locales::text[])
), chains AS MATERIALIZED (
 SELECT r.market_id,r.locale,commerce.translation_locales(r.market_id,r.locale) AS locales FROM requested r
)
SELECT DISTINCT ON (r.market_id,r.locale,t.object_id) t.object_id, r.market_id::text AS market_id, r.locale::text AS locale, t.value
FROM chains r JOIN commerce.translation_fields t ON t.market_id IN ('',r.market_id) AND t.locale=ANY(r.locales)
WHERE t.object_type = @object_type AND t.object_id = ANY(@object_ids::bigint[])
  AND t.field='slug' AND t.value<>'' AND r.market_id IS NOT NULL AND r.locale IS NOT NULL
ORDER BY r.market_id,r.locale,t.object_id,array_position(r.locales,t.locale),(t.market_id<>'') DESC;

-- name: ProjectChildTitles :many
-- Resolve all children of the visible menus or products in one request snapshot.
WITH chain AS MATERIALIZED (SELECT commerce.translation_locales(@market_id::text,@locale::text) AS locales),
children AS (
 SELECT m.id AS owner_id,''::text AS option_name,i->>'key' AS child_key,commerce.translation_child_id(m.id,i->>'key') AS id
 FROM commerce.menus m CROSS JOIN LATERAL commerce.translation_menu_items(m.items) i
 WHERE @kind::text='menu_item' AND m.id=ANY(@owners::bigint[])
 UNION ALL
 SELECT o.product_id,coalesce(o.name,''),v.name,v.id
 FROM commerce.product_options o JOIN commerce.product_option_values v ON v.option_id=o.id
 WHERE @kind='product_option_value' AND o.product_id=ANY(@owners)
)
SELECT DISTINCT ON (c.owner_id,c.option_name,c.child_key) c.owner_id,c.option_name::text AS option_name,c.child_key::text AS child_key,t.value
FROM children c CROSS JOIN chain JOIN commerce.translation_fields t ON t.object_id=c.id AND t.object_type = @kind
 AND t.field=CASE WHEN @kind='menu_item' THEN 'title' ELSE 'name' END AND t.market_id IN ('',@market_id) AND t.locale=ANY(chain.locales) AND t.value<>''
ORDER BY c.owner_id,c.option_name,c.child_key,array_position(chain.locales,t.locale),(t.market_id<>'') DESC;

-- name: CheckoutWording :many
-- Both layers are required separately: the active language's platform
-- defaults must outrank store edits in the source language.
SELECT locale,field,value
FROM commerce.translation_fields
WHERE object_type='checkout' AND object_id=1 AND market_id=''
  AND locale=ANY(@locales::text[]) AND value<>'';
