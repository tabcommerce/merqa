-- Developer theme data (modules/themedata): the public projection of a store's own catalog, content,
-- navigation and reviews that local theme development renders. These queries return only
-- what a shopper could see: active online products, published variants and content, visible collections and
-- approved reviews. The shapes follow the Storefront's own readers (commerce_catalog.sql there).

-- name: ThemeDataProducts :many
-- Visible products by id or slug, each with its taxonomy, options, variants and stock in one round trip.
SELECT p.id, p.title, p.slug, p.product_kind,
       COALESCE(p.description, '')::text AS description,
       COALESCE(p.short_description, '')::text AS short_description,
       COALESCE(p.sku, '')::text AS sku,
       COALESCE(p.regular_price::text, '')::text AS regular_price,
       COALESCE(p.sale_price::text, '')::text AS sale_price,
       COALESCE(p.manage_stock, false)::boolean AS manage_stock,
       COALESCE(p.stock_status, 'instock')::text AS stock_status,
       COALESCE(p.backorders, 'no')::text AS backorders,
       COALESCE(p.vendor, '')::text AS vendor,
       COALESCE(p.product_type, '')::text AS product_type,
       COALESCE(p.seo_title, '')::text AS seo_title,
       COALESCE(p.seo_description, '')::text AS seo_description,
       COALESCE(p.template_suffix, '')::text AS template_suffix,
       commerce.product_images(p.id)::jsonb AS images,
       COALESCE(p.low_stock_threshold, 0)::int AS low_stock_threshold,
       COALESCE((SELECT t.manage_stock_enabled FROM commerce.store_settings t), true)::boolean AS stock_tracked,
       COALESCE((SELECT sum(b.quantity) FROM commerce.stock_balances b
                 JOIN commerce.stock_locations sl ON sl.location_id = b.location_id
                 WHERE b.owner_id = p.id AND sl.active AND sl.fulfills_online), 0)::bigint AS stock,
       COALESCE((SELECT sum(h.quantity) FROM commerce.stock_holds h
                 WHERE h.owner_id = p.id AND h.expires_at > now()), 0)::bigint AS held,
       COALESCE((SELECT jsonb_agg(jsonb_build_object('id', c.id, 'slug', c.slug, 'title', c.title) ORDER BY c.id)
                 FROM commerce.collection_products l JOIN commerce.collections c ON c.id = l.collection_id
                 WHERE l.product_id = p.id AND COALESCE(c.storefront_visible, true)), '[]'::jsonb)::jsonb AS collections,
       COALESCE((SELECT jsonb_agg(t.name ORDER BY t.name)
                 FROM commerce.product_tag_links l JOIN commerce.product_tags t ON t.id = l.tag_id
                 WHERE l.product_id = p.id), '[]'::jsonb)::jsonb AS tags,
       COALESCE((SELECT b.name FROM commerce.product_brand_links l JOIN commerce.product_brands b ON b.id = l.brand_id
                 WHERE l.product_id = p.id ORDER BY b.id LIMIT 1), '')::text AS brand,
       COALESCE((SELECT jsonb_agg(jsonb_build_object('name', o.name, 'values', commerce.option_value_names(o.id)) ORDER BY o.position NULLS LAST, o.id)
                 FROM commerce.product_options o WHERE o.product_id = p.id), '[]'::jsonb)::jsonb AS options,
       COALESCE((SELECT jsonb_agg(jsonb_build_object(
                     'id', v.id, 'title', COALESCE(v.title, ''), 'sku', COALESCE(v.sku, ''),
                     'regular_price', COALESCE(v.regular_price::text, ''), 'sale_price', COALESCE(v.sale_price::text, ''),
                     'manage_stock', COALESCE(v.manage_stock, false), 'stock_status', COALESCE(v.stock_status, 'instock'),
                     'backorders', COALESCE(v.backorders, 'no'), 'image', commerce.media_image(v.image_id), 'option_values', commerce.variant_selected_options(v.id),
                     'stock', COALESCE((SELECT sum(b.quantity) FROM commerce.stock_balances b
                                        JOIN commerce.stock_locations sl ON sl.location_id = b.location_id
                                        WHERE b.owner_id = v.id AND sl.active AND sl.fulfills_online), 0),
                     'held', COALESCE((SELECT sum(h.quantity) FROM commerce.stock_holds h
                                       WHERE h.owner_id = v.id AND h.expires_at > now()), 0))
                     ORDER BY v.position NULLS LAST, v.id)
                 FROM commerce.product_variants v WHERE v.product_id = p.id AND v.status = 'publish'), '[]'::jsonb)::jsonb AS variants
FROM commerce.products p
WHERE p.status = 'active' AND COALESCE(p.online_store, true)
  AND (p.id = ANY(sqlc.arg(ids)::bigint[]) OR p.slug = ANY(sqlc.arg(slugs)::text[]))
ORDER BY p.id
LIMIT 501;

-- name: ThemeDataCollections :many
-- Storefront-visible collections by id or slug, with their visible product count.
SELECT c.id, COALESCE(c.title, '')::text AS title, COALESCE(c.slug, '')::text AS slug, COALESCE(c.description, '')::text AS description,
       commerce.media_image(c.image_id)::jsonb AS image, COALESCE(c.seo_title, '')::text AS seo_title, COALESCE(c.seo_description, '')::text AS seo_description,
       COALESCE(c.template_suffix, '')::text AS template_suffix,
       (SELECT count(*) FROM commerce.collection_products cp JOIN commerce.products p ON p.id = cp.product_id
        WHERE cp.collection_id = c.id AND p.status = 'active' AND COALESCE(p.online_store, true))::bigint AS product_count
FROM commerce.collections c
WHERE COALESCE(c.storefront_visible, true)
  AND (c.id = ANY(sqlc.arg(ids)::bigint[]) OR c.slug = ANY(sqlc.arg(slugs)::text[]))
ORDER BY c.id LIMIT 201;

-- name: ThemeDataContent :many
-- Published pages, blogs and articles by id, or by kind and slug.
SELECT e.id, e.kind, COALESCE(e.blog_id, 0)::bigint AS blog_id, COALESCE(e.title, '')::text AS title, COALESCE(e.slug, '')::text AS slug,
       COALESCE(e.excerpt, '')::text AS excerpt, COALESCE(e.body_html, '')::text AS body_html, COALESCE(e.author_name, '')::text AS author_name,
       commerce.media_image(e.image_id)::jsonb AS image, COALESCE(e.seo_title, '')::text AS seo_title, COALESCE(e.seo_description, '')::text AS seo_description,
       COALESCE(e.template_suffix, '')::text AS template_suffix, COALESCE(e.published_at, e.created_at)::timestamptz AS published_at,
       COALESCE((SELECT b.slug FROM commerce.content_entries b WHERE b.id = e.blog_id AND b.kind = 'blog' AND b.status = 'publish'), '')::text AS blog_slug,
       COALESCE((SELECT b.title FROM commerce.content_entries b WHERE b.id = e.blog_id AND b.kind = 'blog' AND b.status = 'publish'), '')::text AS blog_title
FROM commerce.content_entries e
WHERE e.status = 'publish'
  AND (e.id = ANY(sqlc.arg(ids)::bigint[]) OR (e.slug = sqlc.arg(slug)::text AND sqlc.arg(slug)::text <> '' AND e.kind = ANY(sqlc.arg(kinds)::text[])))
ORDER BY CASE e.kind WHEN 'page' THEN 0 WHEN 'blog' THEN 1 ELSE 2 END, e.id
LIMIT 201;

-- name: ThemeDataBlogArticles :many
-- One page of a blog's published articles, newest first, with the blog's article count.
SELECT e.id, COALESCE(e.title, '')::text AS title, COALESCE(e.slug, '')::text AS slug, COALESCE(e.excerpt, '')::text AS excerpt,
       COALESCE(e.body_html, '')::text AS body_html, COALESCE(e.author_name, '')::text AS author_name, commerce.media_image(e.image_id)::jsonb AS image,
       COALESCE(e.seo_title, '')::text AS seo_title, COALESCE(e.seo_description, '')::text AS seo_description,
       COALESCE(e.template_suffix, '')::text AS template_suffix, COALESCE(e.published_at, e.created_at)::timestamptz AS published_at,
       count(*) OVER () AS total
FROM commerce.content_entries e
WHERE e.status = 'publish' AND e.kind = 'article' AND e.blog_id = sqlc.arg(blog_id)::bigint
ORDER BY COALESCE(e.published_at, e.created_at) DESC, e.id DESC
LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::int;

-- name: ThemeDataMenus :many
SELECT m.id, COALESCE(m.handle, '')::text AS handle, COALESCE(m.title, '')::text AS title, COALESCE(m.items, '[]'::jsonb)::jsonb AS items
FROM commerce.menus m
WHERE m.id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY m.id LIMIT 51;

-- name: ThemeDataMenuTargets :many
-- The public slugs menu items of each kind link to; an item whose target is gone or hidden has no row.
SELECT 'product'::text AS kind, p.id, p.slug::text AS slug, ''::text AS parent_slug FROM commerce.products p
WHERE p.id = ANY(sqlc.arg(product_ids)::bigint[]) AND p.status = 'active' AND COALESCE(p.online_store, true)
UNION ALL
SELECT 'collection'::text, c.id, COALESCE(c.slug, '')::text, ''::text FROM commerce.collections c
WHERE c.id = ANY(sqlc.arg(collection_ids)::bigint[]) AND COALESCE(c.storefront_visible, true)
UNION ALL
SELECT e.kind::text, e.id, COALESCE(e.slug, '')::text,
       COALESCE((SELECT b.slug FROM commerce.content_entries b WHERE b.id = e.blog_id AND b.kind = 'blog'), '')::text
FROM commerce.content_entries e
WHERE e.id = ANY(sqlc.arg(content_ids)::bigint[]) AND e.status = 'publish';

-- name: ThemeDataMedia :many
SELECT f.id, COALESCE(f.url, '')::text AS url, COALESCE(f.alt_text, '')::text AS alt_text,
       COALESCE(f.width, 0)::int AS width, COALESCE(f.height, 0)::int AS height
FROM commerce.media_files f
WHERE f.id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY f.id LIMIT 201;

-- name: ThemeDataReviews :one
-- One page of a product's approved reviews with their approved replies and the rating histogram, read from
-- the public projection (commerce.review_public_records), which already shortens a verified buyer's name.
-- source_id is the store's own review source (nativesource.ID).
WITH ratings AS (
    SELECT a.rating, count(*) AS n FROM commerce.review_public_records a
    WHERE a.source_id = sqlc.arg(source_id) AND a.product_id = sqlc.arg(product_id) AND a.parent_id IS NULL
    GROUP BY a.rating
), items AS (
    SELECT r.id, r.product_id, r.reviewer, r.body AS text, r.title, r.rating, r.verified, r.created_at,
           COALESCE((SELECT jsonb_agg(to_jsonb(child) ORDER BY child.id) FROM (
              SELECT c.id, c.body AS text, c.reviewer FROM commerce.review_public_records c
              WHERE c.source_id = sqlc.arg(source_id) AND c.product_id = r.product_id AND c.parent_id = r.id
              ORDER BY c.id LIMIT 20
) child), '[]') AS replies
    FROM commerce.review_public_records r
    WHERE r.source_id = sqlc.arg(source_id) AND r.product_id = sqlc.arg(product_id) AND r.parent_id IS NULL
      AND (sqlc.arg(stars)::smallint = 0 OR r.rating = sqlc.arg(stars))
    ORDER BY r.created_at DESC, r.id DESC LIMIT 10 OFFSET sqlc.arg(start_at)::integer
)
SELECT COALESCE((SELECT jsonb_object_agg(rating, n) FROM ratings WHERE rating > 0), '{}'::jsonb)::jsonb AS rating_counts,
       COALESCE((SELECT sum(n) FROM ratings WHERE sqlc.arg(stars)::smallint = 0 OR rating = sqlc.arg(stars)), 0)::bigint AS total,
       COALESCE((SELECT jsonb_agg(to_jsonb(items) ORDER BY created_at DESC, id DESC) FROM items), '[]'::jsonb)::jsonb AS items;

-- Custom Data graph reads (domain/storefront/customgraph): the same public projection the
-- Storefront reads, so CLI preview renders what the store renders.

-- name: ThemeDataCustomFields :many
SELECT d.owner_type::text AS owner_type, d.owner_id::bigint AS owner_id, f.namespace::text AS namespace, f.key::text AS key,
       f.value_type::text AS value_type, f.is_list::boolean AS is_list, (d.values_json -> f.namespace -> f.key)::jsonb AS value
FROM commerce.native_metafield_documents d
JOIN commerce.native_field_definitions f ON f.owner_type = d.owner_type AND f.public_read
WHERE ((d.owner_type = 'product' AND d.owner_id = ANY(@products::bigint[]))
    OR (d.owner_type = 'variant' AND d.owner_id = ANY(@variants::bigint[])))
  AND d.values_json -> f.namespace -> f.key IS NOT NULL
ORDER BY d.owner_type, d.owner_id, f.namespace, f.key;

-- name: ThemeDataVariantProducts :many
SELECT v.id::bigint AS variant_id, v.product_id::bigint AS product_id
FROM commerce.product_variants v
WHERE v.id = ANY(@ids::bigint[]) AND v.status = 'publish';

-- name: ThemeDataMetaobjectByHandle :one
SELECT id FROM commerce.public_metaobjects WHERE type = @type AND handle = @handle;

-- name: ThemeDataMetaobjectNodes :many
SELECT m.id::bigint AS id, m.type::text AS type, m.handle::text AS handle, m.fields::jsonb AS fields,
       COALESCE((SELECT jsonb_object_agg(e.key, to_jsonb(e.targets)) FROM commerce.public_metaobject_edges e
                 WHERE e.type = m.type AND e.entry_id = m.id), '{}'::jsonb)::jsonb AS edges
FROM commerce.public_metaobjects m
WHERE m.id = ANY(@ids::bigint[])
ORDER BY m.id;

-- name: ThemeDataMetaobjectFieldTypes :many
SELECT type::text AS type, key::text AS key, value_type::text AS value_type, is_list::boolean AS is_list
FROM commerce.public_metaobject_fields
WHERE type = ANY(@types::text[]);
