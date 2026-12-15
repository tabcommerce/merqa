-- Collection membership for the products a write changed.
--
-- target_products names the changed products; 0 in it means every product.
-- With every collection selected (0 in target_collections) and named products,
-- only the collections those products belong to or now match are ranked again:
-- the position of every other row depends on products the write left alone.
-- Listed and excluded product ids are joined as sets, so a large manual
-- collection costs one pass over its ids.
--
-- One product, a term's products and the whole catalog need different plans.
-- A pooled connection that settled on a generic one would run them all with it.
CREATE FUNCTION commerce.recompute_collection_members(target_collections bigint[], target_products bigint[], native_source uuid) RETURNS TABLE(collection_id bigint, product_id bigint)
    LANGUAGE sql
    SET plan_cache_mode TO 'force_custom_plan'
    AS $$
WITH selected AS (
    SELECT c.id,c.sort_order,c.sources,c.rules,
       CASE WHEN jsonb_typeof(c.sources)='array' THEN jsonb_array_length(c.sources)>0 ELSE false END AS stored
    FROM commerce.collections c
    WHERE (0=ANY(target_collections) OR c.id=ANY(target_collections))
), sources AS (
    SELECT c.id,s.ord,s.source FROM selected c CROSS JOIN LATERAL
        jsonb_array_elements(CASE WHEN c.stored THEN c.sources
          ELSE jsonb_build_array(jsonb_build_object('rules',c.rules)) END) WITH ORDINALITY s(source,ord)
), listed AS (
    SELECT s.id,s.ord,v.product FROM sources s
    CROSS JOIN LATERAL jsonb_array_elements_text(nullif(s.source->'product_ids','null'::jsonb)) v(product)
    UNION ALL
    SELECT c.id,1,l.product_id::text FROM selected c
    JOIN commerce.collection_products l ON l.collection_id=c.id AND l.manual
    WHERE NOT c.stored
), excluded AS (
    SELECT s.id,s.ord,v.product FROM sources s
    CROSS JOIN LATERAL jsonb_array_elements_text(nullif(s.source->'excluded_product_ids','null'::jsonb)) v(product)
), ruled AS MATERIALIZED (
    SELECT s.id,s.ord,s.source#>>'{rules,match}' AS match,s.source#>'{rules,conditions}' AS conditions
    FROM sources s
    WHERE nullif(s.source#>'{rules,conditions}','null'::jsonb) IS NOT NULL AND s.source#>'{rules,conditions}'<>'[]'::jsonb
), targets AS (
    SELECT p.id,p.title,p.vendor,p.product_type,p.stock_status,p.product_kind,p.sale_price,p.regular_price
    FROM commerce.products p WHERE 0=ANY(target_products)
    UNION ALL
    SELECT p.id,p.title,p.vendor,p.product_type,p.stock_status,p.product_kind,p.sale_price,p.regular_price
    FROM commerce.products p WHERE p.id=ANY(target_products) AND NOT 0=ANY(target_products)
), hits AS (
    SELECT l.id AS collection_id,l.ord,p.id AS product_id,true AS manual
    FROM listed l JOIN targets p ON p.id::text=l.product
    UNION ALL
    SELECT s.id,s.ord,p.id,false
    FROM ruled s CROSS JOIN targets p
    WHERE (SELECT CASE WHEN s.match='any' THEN bool_or(matched) ELSE bool_and(matched) END
            FROM jsonb_array_elements(s.conditions) condition
            CROSS JOIN LATERAL (SELECT condition->>'field' AS field,condition->>'operator' AS op,lower(trim(condition->>'value')) AS val) c
            CROSS JOIN LATERAL (SELECT CASE c.field
              WHEN 'metafield' THEN (
                SELECT CASE
                  WHEN d.is_list THEN (doc.values_json #> ARRAY[d.namespace,d.key]) ? (condition->>'value')
                  WHEN d.value_type IN ('number_integer','number_decimal') THEN CASE c.op
                    WHEN 'gt' THEN v.val::numeric > c.val::numeric WHEN 'gte' THEN v.val::numeric >= c.val::numeric
                    WHEN 'lt' THEN v.val::numeric < c.val::numeric WHEN 'lte' THEN v.val::numeric <= c.val::numeric
                    ELSE v.val::numeric = c.val::numeric END
                  WHEN d.value_type='date' THEN CASE c.op WHEN 'before' THEN v.val COLLATE "C" < c.val ELSE v.val COLLATE "C" > c.val END
                  ELSE CASE c.op WHEN 'starts_with' THEN starts_with(v.val,condition->>'value')
                    WHEN 'contains' THEN strpos(v.val,condition->>'value')>0 ELSE v.val=condition->>'value' END
                  END
                FROM commerce.native_field_definitions d
                JOIN commerce.native_metafield_documents doc ON doc.owner_type='product' AND doc.owner_id=p.id
                  AND doc.source_id=native_source
                CROSS JOIN LATERAL (SELECT doc.values_json #>> ARRAY[d.namespace,d.key] AS val) v
                WHERE d.owner_type='product' AND d.namespace || '.' || d.key=condition->>'metafield_key')
              WHEN 'title' THEN CASE WHEN c.op IN ('contains','not_contains') THEN strpos(lower(p.title),c.val)>0 ELSE lower(p.title)=c.val END
              WHEN 'vendor' THEN lower(coalesce(p.vendor,''))=c.val
              WHEN 'product_type' THEN lower(coalesce(p.product_type,''))=c.val
              WHEN 'stock_status' THEN coalesce(p.stock_status,'instock')=c.val
              WHEN 'price' THEN CASE WHEN c.op='gt' THEN price.effective>c.val::numeric ELSE price.effective<c.val::numeric END
              WHEN 'on_sale' THEN coalesce(price.on_sale,false)
              WHEN 'tag' THEN EXISTS (SELECT FROM commerce.product_tags t JOIN commerce.product_tag_links l ON l.tag_id=t.id WHERE l.product_id=p.id AND lower(t.name)=c.val)
              WHEN 'brand' THEN EXISTS (SELECT FROM commerce.product_brands t JOIN commerce.product_brand_links l ON l.brand_id=t.id WHERE l.product_id=p.id AND lower(t.name)=c.val)
              ELSE NULL END AS truth
              FROM (SELECT CASE WHEN p.product_kind='variable' THEN min(coalesce(v.sale_price,v.regular_price)) ELSE coalesce(p.sale_price,p.regular_price) END AS effective,
                       CASE WHEN p.product_kind='variable' THEN bool_or(v.sale_price<v.regular_price) ELSE p.sale_price<p.regular_price END AS on_sale
                    FROM commerce.product_variants v
                    WHERE v.product_id=p.id AND v.status='publish' AND c.field IN ('price','on_sale')) price) m
            CROSS JOIN LATERAL (SELECT coalesce(m.truth <> (c.op IN ('neq','not_contains','is_false')),false) AS matched) result
            WHERE NOT coalesce((condition->>'disabled')::bool,false))
), matches AS (
    SELECT h.collection_id,h.product_id,bool_or(h.manual) AS manual FROM hits h
    WHERE NOT EXISTS (SELECT FROM excluded e WHERE e.id=h.collection_id AND e.ord=h.ord AND e.product=h.product_id::text)
    GROUP BY h.collection_id,h.product_id
), affected AS (
    SELECT c.id,c.sort_order FROM selected c
    WHERE 0=ANY(target_products) OR NOT 0=ANY(target_collections)
       OR c.id IN (SELECT m.collection_id FROM matches m)
       OR c.id IN (SELECT l.collection_id FROM commerce.collection_products l WHERE l.product_id=ANY(target_products))
), ranked_input AS (
    SELECT m.collection_id,m.product_id,m.manual FROM matches m
    UNION ALL
    SELECT l.collection_id,l.product_id,l.manual
    FROM affected a JOIN commerce.collection_products l ON l.collection_id=a.id
    WHERE NOT 0=ANY(target_products) AND l.product_id<>ALL(target_products)
), members AS (
    SELECT r.collection_id,r.product_id,r.manual,row_number() OVER (PARTITION BY r.collection_id ORDER BY
       CASE WHEN a.sort_order='title_desc' THEN lower(p.title) END DESC, CASE WHEN a.sort_order='oldest' THEN p.created_at END,
       CASE WHEN a.sort_order='newest' THEN p.created_at END DESC,lower(p.title),r.product_id)::int AS pos
    FROM ranked_input r JOIN affected a ON a.id=r.collection_id JOIN commerce.products p ON p.id=r.product_id
), removed AS (
    DELETE FROM commerce.collection_products l USING affected a WHERE l.collection_id=a.id
      AND (0=ANY(target_products) OR l.product_id=ANY(target_products))
      AND NOT EXISTS (SELECT FROM matches m WHERE m.collection_id=l.collection_id AND m.product_id=l.product_id)
    RETURNING l.collection_id,l.product_id
), written AS (
INSERT INTO commerce.collection_products AS current(collection_id,product_id,position,manual)
SELECT m.collection_id,m.product_id,m.pos,m.manual FROM members m
LEFT JOIN commerce.collection_products l ON l.collection_id=m.collection_id AND l.product_id=m.product_id
WHERE l.collection_id IS NULL OR (l.position,l.manual) IS DISTINCT FROM (m.pos,m.manual)
ON CONFLICT(collection_id,product_id) DO UPDATE SET position=excluded.position,manual=excluded.manual
WHERE (current.position,current.manual) IS DISTINCT FROM (excluded.position,excluded.manual)
RETURNING current.collection_id,current.product_id
)
SELECT * FROM removed UNION SELECT * FROM written;
$$;

-- The single-product signature keeps its meaning: 0 is every product.
CREATE OR REPLACE FUNCTION commerce.recompute_collection_members(target_collections bigint[], target_product bigint, native_source uuid) RETURNS TABLE(collection_id bigint, product_id bigint)
    LANGUAGE sql
    AS $$
SELECT r.collection_id,r.product_id
FROM commerce.recompute_collection_members(target_collections,ARRAY[target_product],native_source) r;
$$;

-- Catalog reads reach variants, options, memberships and links by product,
-- and filters reach products by tag, brand or collection.
CREATE INDEX product_variants_product ON commerce.product_variants (product_id, position, id);
CREATE INDEX product_options_product ON commerce.product_options (product_id);
CREATE INDEX collection_products_product ON commerce.collection_products (product_id, collection_id);
CREATE INDEX product_tag_links_tag ON commerce.product_tag_links (tag_id, product_id);
CREATE INDEX product_brand_links_brand ON commerce.product_brand_links (brand_id, product_id);
CREATE INDEX stock_holds_owner ON commerce.stock_holds (owner_id);

-- SKUs may repeat in imported catalogs, so these are not unique. They are not
-- partial either: the SKU checks compare lower(sku) with parameters, which
-- cannot prove a predicate.
CREATE INDEX products_sku ON commerce.products (lower(sku));
CREATE INDEX product_variants_sku ON commerce.product_variants (lower(sku));

-- Order children are read by order; customers by their orders and address.
CREATE INDEX order_lines_order ON commerce.order_lines (order_id);
CREATE INDEX order_fulfillments_order ON commerce.order_fulfillments (order_id);
CREATE INDEX order_shipping_lines_order ON commerce.order_shipping_lines (order_id);
CREATE INDEX order_refunds_order ON commerce.order_refunds (order_id);
CREATE INDEX order_returns_order ON commerce.order_returns (order_id);
CREATE INDEX order_notes_order ON commerce.order_notes (order_id);
CREATE INDEX order_discounts_order ON commerce.order_discounts (order_id);
CREATE INDEX orders_customer ON commerce.orders (customer_id, created_at DESC);
CREATE INDEX customers_email ON commerce.customers (lower(btrim(email)));
