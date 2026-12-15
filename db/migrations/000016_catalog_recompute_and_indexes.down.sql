DROP INDEX commerce.product_variants_product,
    commerce.product_options_product,
    commerce.collection_products_product,
    commerce.product_tag_links_tag,
    commerce.product_brand_links_brand,
    commerce.stock_holds_owner,
    commerce.products_sku,
    commerce.product_variants_sku,
    commerce.order_lines_order,
    commerce.order_fulfillments_order,
    commerce.order_shipping_lines_order,
    commerce.order_refunds_order,
    commerce.order_returns_order,
    commerce.order_notes_order,
    commerce.order_discounts_order,
    commerce.orders_customer,
    commerce.customers_email;

DROP FUNCTION commerce.recompute_collection_members(bigint[],bigint[],uuid);

CREATE OR REPLACE FUNCTION commerce.recompute_collection_members(target_collections bigint[], target_product bigint, native_source uuid) RETURNS TABLE(collection_id bigint, product_id bigint)
    LANGUAGE sql
    AS $$
WITH selected AS (
    SELECT c.id,c.sort_order,c.mode,c.sources,c.rules FROM commerce.collections c
    WHERE (0=ANY(target_collections) OR c.id=ANY(target_collections))
), sources AS (
    SELECT c.id,c.sort_order,src AS source FROM selected c CROSS JOIN LATERAL
        jsonb_array_elements(CASE WHEN jsonb_typeof(c.sources)='array' AND jsonb_array_length(c.sources)>0 THEN c.sources
          ELSE jsonb_build_array(jsonb_build_object('rules',c.rules,'product_ids',
            (SELECT coalesce(jsonb_agg(cp.product_id),'[]') FROM commerce.collection_products cp
             WHERE cp.collection_id=c.id AND cp.manual))) END) src
), matches AS (
    SELECT s.id AS collection_id,p.id AS product_id,p.title,p.created_at,s.sort_order,
       bool_or(EXISTS (SELECT FROM jsonb_array_elements_text(nullif(s.source->'product_ids','null'::jsonb)) v WHERE v=p.id::text)) AS manual
    FROM sources s JOIN commerce.products p ON (target_product=0 OR p.id=target_product)
    WHERE NOT EXISTS (SELECT FROM jsonb_array_elements_text(nullif(s.source->'excluded_product_ids','null'::jsonb)) v WHERE v=p.id::text)
      AND (EXISTS (SELECT FROM jsonb_array_elements_text(nullif(s.source->'product_ids','null'::jsonb)) v WHERE v=p.id::text)
        OR (SELECT CASE WHEN s.source#>>'{rules,match}'='any' THEN bool_or(matched) ELSE bool_and(matched) END
            FROM jsonb_array_elements(nullif(s.source#>'{rules,conditions}','null'::jsonb)) condition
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
                    FROM commerce.product_variants v WHERE v.product_id=p.id AND v.status='publish') price) m
            CROSS JOIN LATERAL (SELECT coalesce(m.truth <> (c.op IN ('neq','not_contains','is_false')),false) AS matched) result
            WHERE NOT coalesce((condition->>'disabled')::bool,false)))
    GROUP BY s.id,p.id,p.title,p.created_at,s.sort_order
)
, ranked_input AS (
    SELECT * FROM matches
    UNION ALL
    SELECT c.id,p.id,p.title,p.created_at,c.sort_order,l.manual
    FROM selected c JOIN commerce.collection_products l ON l.collection_id=c.id
    JOIN commerce.products p ON p.id=l.product_id
    WHERE target_product<>0 AND l.product_id<>target_product
), members AS (
    SELECT m.*,row_number() OVER (PARTITION BY collection_id ORDER BY
       CASE WHEN sort_order='title_desc' THEN lower(title) END DESC, CASE WHEN sort_order='oldest' THEN created_at END,
       CASE WHEN sort_order='newest' THEN created_at END DESC,lower(title),product_id)::int AS pos FROM ranked_input m
), removed AS (
    DELETE FROM commerce.collection_products l USING selected c WHERE l.collection_id=c.id
      AND NOT EXISTS (SELECT FROM members m WHERE m.collection_id=l.collection_id AND m.product_id=l.product_id)
    RETURNING l.collection_id,l.product_id
), written AS (
INSERT INTO commerce.collection_products AS current(collection_id,product_id,position,manual)
SELECT m.collection_id,m.product_id,m.pos,m.manual FROM members m
ON CONFLICT(collection_id,product_id) DO UPDATE SET position=excluded.position,manual=excluded.manual
WHERE (current.position,current.manual) IS DISTINCT FROM (excluded.position,excluded.manual)
RETURNING current.collection_id,current.product_id
)
SELECT * FROM removed UNION SELECT * FROM written;
$$;
