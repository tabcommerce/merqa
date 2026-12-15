-- The commerce sample of a theme preview (modules/commercepreview), read from the store's own rows. Nothing
-- is copied or cached: the preview renders these rows where they live.

-- name: CommercePreviewSample :many
-- What a preview of the store can show for the resources its template names: the visible products, published
-- content, storefront collections and menus among the given ids. A template that names no
-- product takes the 24 newest visible products instead. Every sampled variable product brings up to 8 of its
-- published variants, and the store's first 3 menus are always part of the sample. At most 500 rows.
WITH picked AS (
    SELECT p.id, p.title, p.slug, p.product_kind FROM commerce.products p
    WHERE p.status = 'active' AND COALESCE(p.online_store, true)
      AND p.id = ANY(sqlc.arg(product_ids)::bigint[])
    UNION
    SELECT w.id, w.title, w.slug, w.product_kind FROM (
        SELECT p.id, p.title, p.slug, p.product_kind FROM commerce.products p
        WHERE p.status = 'active' AND COALESCE(p.online_store, true)
          AND cardinality(sqlc.arg(product_ids)::bigint[]) = 0
        ORDER BY p.created_at DESC, p.id DESC LIMIT 24) w
), children AS (
    SELECT v.id, v.product_id, COALESCE(v.title, '') AS title,
           row_number() OVER (PARTITION BY v.product_id ORDER BY v.position NULLS LAST, v.id) AS n
    FROM commerce.product_variants v JOIN picked p ON p.id = v.product_id AND p.product_kind = 'variable'
    WHERE v.status = 'publish'
), sample AS (
    SELECT 'product'::text AS kind, p.id, 0::bigint AS parent_id, p.title::text AS title, p.slug::text AS handle FROM picked p
    UNION ALL
    SELECT 'variation'::text, c.id, c.product_id, c.title::text, ''::text FROM children c WHERE c.n <= 8
    UNION ALL
    SELECT 'content'::text, e.id, COALESCE(e.blog_id, 0)::bigint, COALESCE(e.title, '')::text, COALESCE(e.slug, '')::text
    FROM commerce.content_entries e
    WHERE e.status = 'publish' AND e.id = ANY(sqlc.arg(content_ids)::bigint[])
    UNION ALL
    SELECT 'collection'::text, c.id, 0::bigint, COALESCE(c.title, '')::text, COALESCE(c.slug, '')::text
    FROM commerce.collections c
    WHERE COALESCE(c.storefront_visible, true) AND c.id = ANY(sqlc.arg(collection_ids)::bigint[])
    UNION ALL
    SELECT 'menu'::text, m.id, 0::bigint, COALESCE(m.title, '')::text, COALESCE(m.handle, '')::text
    FROM commerce.menus m
    WHERE (m.id = ANY(sqlc.arg(menu_ids)::bigint[]) OR m.id IN (
        SELECT d.id FROM commerce.menus d  ORDER BY d.id LIMIT 3))
)
SELECT s.kind, s.id, s.parent_id, s.title, s.handle FROM sample s
ORDER BY s.kind, s.id
LIMIT 500;
