-- A product save ranked every member of each collection the product is in:
-- 100 ms and more for a product in a collection of 25,000, and a product that
-- moved rewrote every row behind it.
--
-- Positions now order a collection's members without being consecutive. A full
-- ranking writes them 1024 apart and keeps the stored ones while they already
-- give the right order. A write that names up to 32 products reads and writes
-- those products' rows only: a row whose neighbours still agree with it stays,
-- a new or moved one takes the middle of the gap it belongs in, and a
-- collection is spaced out again only when that gap is used up.
--
-- Readers order by position and never read its value.

-- Stored positions are spaced out once here, so the first product a collection
-- takes in after the upgrade does not pay for it.
UPDATE commerce.collection_products l SET position=l.position*1024
WHERE l.collection_id IN (SELECT m.collection_id FROM commerce.collection_products m GROUP BY m.collection_id
                          HAVING min(m.position)>=0 AND max(m.position)<=2000000);

-- A member's neighbours are found by position.
CREATE INDEX collection_products_position ON commerce.collection_products (collection_id, position, product_id);

-- The collections each target product belongs in, by list or by rule. For up
-- to 8 named products each list is searched for the product's id instead of
-- being unpacked.
CREATE FUNCTION commerce.collection_member_matches(target_collections bigint[], target_products bigint[], native_source uuid) RETURNS TABLE(collection_id bigint, product_id bigint, manual boolean)
    LANGUAGE sql STABLE
    SET plan_cache_mode TO 'force_custom_plan'
    SET jit TO 'off'
    AS $$
WITH selected AS (
    SELECT c.id,c.sources,c.rules,
       CASE WHEN jsonb_typeof(c.sources)='array' THEN jsonb_array_length(c.sources)>0 ELSE false END AS stored
    -- A long product list is stored compressed and every function that reads
    -- it would unpack it again; the subquery hands on one unpacked copy.
    FROM (SELECT c.id,c.rules,c.sources #> '{}' AS sources FROM commerce.collections c
          WHERE (0=ANY(target_collections) OR c.id=ANY(target_collections)) OFFSET 0) c
), sources AS (
    SELECT c.id,s.ord,s.source FROM selected c CROSS JOIN LATERAL
        jsonb_array_elements(CASE WHEN c.stored THEN c.sources
          ELSE jsonb_build_array(jsonb_build_object('rules',c.rules)) END) WITH ORDINALITY s(source,ord)
), listed AS (
    SELECT s.id,s.ord,v.product FROM sources s
    CROSS JOIN LATERAL jsonb_array_elements_text(nullif(s.source->'product_ids','null'::jsonb)) v(product)
    WHERE 0=ANY(target_products) OR cardinality(target_products)>8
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
    SELECT s.id,s.ord,p.id,true
    FROM sources s JOIN targets p ON s.source->'product_ids' @> to_jsonb(p.id) OR s.source->'product_ids' @> to_jsonb(p.id::text)
    WHERE NOT 0=ANY(target_products) AND cardinality(target_products)<=8
    UNION ALL
    SELECT c.id,1,l.product_id,true FROM selected c
    JOIN commerce.collection_products l ON l.collection_id=c.id AND l.manual
    JOIN targets p ON p.id=l.product_id
    WHERE NOT c.stored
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
)
SELECT m.collection_id,m.product_id,m.manual FROM matches m;
$$;

-- Whether member comes before target in a collection sorted by sort.
CREATE FUNCTION commerce.collection_member_precedes(sort text, member bigint, target bigint) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
SELECT CASE sort
    WHEN 'title_desc' THEN lower(m.title)>lower(t.title) OR (lower(m.title)=lower(t.title) AND m.id<t.id)
    WHEN 'oldest' THEN (m.created_at,lower(m.title),m.id)<(t.created_at,lower(t.title),t.id)
    WHEN 'newest' THEN m.created_at>t.created_at OR (m.created_at=t.created_at AND (lower(m.title),m.id)<(lower(t.title),t.id))
    ELSE (lower(m.title),m.id)<(lower(t.title),t.id) END
FROM commerce.products m, commerce.products t WHERE m.id=member AND t.id=target;
$$;

-- The position target takes among the other members of the collection, which
-- are taken to be in order; held is the position it has now, if any. NULL when
-- no position is free where it belongs.
CREATE FUNCTION commerce.collection_member_position(collection bigint, target bigint, held integer) RETURNS integer
    LANGUAGE plpgsql STABLE
    AS $$
DECLARE
    sort text;
    low bigint;
    high bigint;
    middle bigint;
    below record;
    above record;
    has_low boolean := false;
    has_high boolean := false;
BEGIN
    SELECT coalesce(c.sort_order,'') INTO sort FROM commerce.collections c WHERE c.id=collection;
    IF EXISTS (SELECT FROM commerce.collection_products l WHERE l.collection_id=collection AND l.position IS NULL AND l.product_id<>target) THEN
        RETURN NULL;
    END IF;
    IF held IS NOT NULL THEN
        SELECT l.product_id INTO below FROM commerce.collection_products l
        WHERE l.collection_id=collection AND l.position<held ORDER BY l.position DESC,l.product_id DESC LIMIT 1;
        has_low := FOUND;
        SELECT l.product_id INTO above FROM commerce.collection_products l
        WHERE l.collection_id=collection AND l.position>held ORDER BY l.position,l.product_id LIMIT 1;
        IF (NOT has_low OR commerce.collection_member_precedes(sort,below.product_id,target))
           AND (NOT FOUND OR NOT commerce.collection_member_precedes(sort,above.product_id,target))
           AND NOT EXISTS (SELECT FROM commerce.collection_products l WHERE l.collection_id=collection AND l.position=held AND l.product_id<>target) THEN
            RETURN held;
        END IF;
        has_low := false;
    END IF;
    SELECT min(l.position)::bigint-1,max(l.position)::bigint+1 INTO low,high
    FROM commerce.collection_products l WHERE l.collection_id=collection AND l.product_id<>target;
    IF low IS NULL THEN
        RETURN 1024;
    END IF;
    -- Members up to low come before the target and members from high on
    -- come after it. Each round halves the positions between the two.
    WHILE high-low>1 LOOP
        middle := low+(high-low)/2;
        SELECT l.position,l.product_id INTO above FROM commerce.collection_products l
        WHERE l.collection_id=collection AND l.position>=middle AND l.position<high AND l.product_id<>target ORDER BY l.position,l.product_id LIMIT 1;
        IF FOUND THEN
            IF commerce.collection_member_precedes(sort,above.product_id,target) THEN
                low := above.position;
                has_low := true;
                CONTINUE;
            END IF;
            high := above.position;
            has_high := true;
        END IF;
        SELECT l.position,l.product_id INTO below FROM commerce.collection_products l
        WHERE l.collection_id=collection AND l.position>low AND l.position<middle AND l.product_id<>target ORDER BY l.position DESC,l.product_id DESC LIMIT 1;
        EXIT WHEN NOT FOUND;
        IF commerce.collection_member_precedes(sort,below.product_id,target) THEN
            low := below.position;
            has_low := true;
            EXIT;
        END IF;
        high := below.position;
        has_high := true;
    END LOOP;
    middle := CASE WHEN has_low AND has_high THEN low+(high-low)/2 WHEN has_low THEN low+1024 ELSE high-1024 END;
    IF middle<=low AND has_low OR middle>=high AND has_high OR middle NOT BETWEEN -2147483648 AND 2147483647 THEN
        RETURN NULL;
    END IF;
    RETURN middle;
END;
$$;

CREATE OR REPLACE FUNCTION commerce.recompute_collection_members(target_collections bigint[], target_products bigint[], native_source uuid) RETURNS TABLE(collection_id bigint, product_id bigint)
    LANGUAGE plpgsql
    SET plan_cache_mode TO 'force_custom_plan'
    SET jit TO 'off'
    AS $$
#variable_conflict use_column
DECLARE
    pair record;
    place integer;
BEGIN
    IF 0=ANY(target_products) OR cardinality(target_products)>32 THEN
        RETURN QUERY
        WITH matches AS MATERIALIZED (
            SELECT m.collection_id,m.product_id,m.manual FROM commerce.collection_member_matches(target_collections,target_products,native_source) m
        ), affected AS (
            SELECT c.id,c.sort_order FROM commerce.collections c
            WHERE (0=ANY(target_collections) OR c.id=ANY(target_collections))
              AND (0=ANY(target_products) OR NOT 0=ANY(target_collections)
               OR c.id IN (SELECT m.collection_id FROM matches m)
               OR c.id IN (SELECT l.collection_id FROM commerce.collection_products l WHERE l.product_id=ANY(target_products)))
        ), ranked_input AS (
            SELECT m.collection_id,m.product_id,m.manual FROM matches m
            UNION ALL
            SELECT l.collection_id,l.product_id,l.manual
            FROM affected a JOIN commerce.collection_products l ON l.collection_id=a.id
            WHERE NOT 0=ANY(target_products) AND l.product_id<>ALL(target_products)
        ), members AS (
            SELECT r.collection_id,r.product_id,r.manual,l.position AS held,l.manual AS was_manual,l.collection_id IS NOT NULL AS stored,
               count(*) OVER (PARTITION BY r.collection_id) AS size,
               row_number() OVER (PARTITION BY r.collection_id ORDER BY
               CASE WHEN a.sort_order='title_desc' THEN lower(p.title) END DESC, CASE WHEN a.sort_order='oldest' THEN p.created_at END,
               CASE WHEN a.sort_order='newest' THEN p.created_at END DESC,lower(p.title),r.product_id) AS pos
            FROM ranked_input r JOIN affected a ON a.id=r.collection_id JOIN commerce.products p ON p.id=r.product_id
            LEFT JOIN commerce.collection_products l ON l.collection_id=r.collection_id AND l.product_id=r.product_id
        ), ordered AS (
            SELECT m.*,lag(m.held) OVER (PARTITION BY m.collection_id ORDER BY m.pos) AS held_before FROM members m
        ), settled AS (
            -- Collections whose stored positions already give this order keep them.
            SELECT o.collection_id FROM ordered o GROUP BY o.collection_id
            HAVING bool_and(o.held IS NOT NULL AND (o.pos=1 OR o.held>o.held_before))
        ), placed AS (
            SELECT o.collection_id,o.product_id,o.manual,o.held,o.was_manual,o.stored,
               CASE WHEN s.collection_id IS NOT NULL THEN o.held ELSE (o.pos*least(1024,2147483647/(o.size+1)))::int END AS position
            FROM ordered o LEFT JOIN settled s ON s.collection_id=o.collection_id
        ), removed AS (
            DELETE FROM commerce.collection_products l USING affected a WHERE l.collection_id=a.id
              AND (0=ANY(target_products) OR l.product_id=ANY(target_products))
              AND NOT EXISTS (SELECT FROM matches m WHERE m.collection_id=l.collection_id AND m.product_id=l.product_id)
            RETURNING l.collection_id,l.product_id
        ), written AS (
            INSERT INTO commerce.collection_products AS current(collection_id,product_id,position,manual)
            SELECT m.collection_id,m.product_id,m.position,m.manual FROM placed m
            WHERE NOT m.stored OR (m.held,m.was_manual) IS DISTINCT FROM (m.position,m.manual)
            ON CONFLICT(collection_id,product_id) DO UPDATE SET position=excluded.position,manual=excluded.manual
            WHERE (current.position,current.manual) IS DISTINCT FROM (excluded.position,excluded.manual)
            RETURNING current.collection_id,current.product_id
        )
        SELECT * FROM removed UNION SELECT * FROM written;
        RETURN;
    END IF;

    FOR pair IN
        WITH matches AS MATERIALIZED (
            SELECT m.collection_id,m.product_id,m.manual FROM commerce.collection_member_matches(target_collections,target_products,native_source) m
        )
        SELECT coalesce(m.collection_id,l.collection_id) AS collection,coalesce(m.product_id,l.product_id) AS product,
           m.collection_id IS NOT NULL AS member,m.manual,l.collection_id IS NOT NULL AS stored,l.position AS held,l.manual AS was_manual
        FROM matches m FULL JOIN (
            SELECT l.collection_id,l.product_id,l.position,l.manual FROM commerce.collection_products l
            WHERE l.product_id=ANY(target_products) AND (0=ANY(target_collections) OR l.collection_id=ANY(target_collections))
        ) l ON l.collection_id=m.collection_id AND l.product_id=m.product_id
        ORDER BY 1,2
    LOOP
        IF NOT pair.member THEN
            DELETE FROM commerce.collection_products l WHERE l.collection_id=pair.collection AND l.product_id=pair.product;
            collection_id := pair.collection; product_id := pair.product;
            RETURN NEXT;
            CONTINUE;
        END IF;
        place := commerce.collection_member_position(pair.collection,pair.product,pair.held);
        IF place IS NULL THEN
            -- No position is free where the product belongs: the collection's members are spaced out again.
            INSERT INTO commerce.collection_products(collection_id,product_id,manual) VALUES (pair.collection,pair.product,pair.manual)
            ON CONFLICT(collection_id,product_id) DO UPDATE SET manual=excluded.manual;
            UPDATE commerce.collection_products l SET position=r.position
            FROM (SELECT m.product_id,(row_number() OVER (ORDER BY
                    CASE WHEN c.sort_order='title_desc' THEN lower(p.title) END DESC, CASE WHEN c.sort_order='oldest' THEN p.created_at END,
                    CASE WHEN c.sort_order='newest' THEN p.created_at END DESC,lower(p.title),m.product_id)
                    *least(1024,2147483647/(count(*) OVER ()+1)))::int AS position
                  FROM commerce.collection_products m JOIN commerce.collections c ON c.id=m.collection_id JOIN commerce.products p ON p.id=m.product_id
                  WHERE m.collection_id=pair.collection) r
            WHERE l.collection_id=pair.collection AND l.product_id=r.product_id AND l.position IS DISTINCT FROM r.position;
        ELSIF NOT pair.stored OR (pair.held,pair.was_manual) IS DISTINCT FROM (place,pair.manual) THEN
            INSERT INTO commerce.collection_products(collection_id,product_id,position,manual) VALUES (pair.collection,pair.product,place,pair.manual)
            ON CONFLICT(collection_id,product_id) DO UPDATE SET position=excluded.position,manual=excluded.manual;
        ELSE
            CONTINUE;
        END IF;
        collection_id := pair.collection; product_id := pair.product;
        RETURN NEXT;
    END LOOP;
END;
$$;

-- The Admin's order list reads its newest orders, the newest of one status and
-- the few a payment dispute holds without visiting the rest.
CREATE INDEX orders_created ON commerce.orders (created_at DESC, id DESC);
CREATE INDEX orders_state_created ON commerce.orders (order_state, created_at DESC, id DESC);
CREATE INDEX orders_disputed ON commerce.orders (created_at DESC, id DESC) WHERE 'dispute' = ANY (fulfillment_holds);
