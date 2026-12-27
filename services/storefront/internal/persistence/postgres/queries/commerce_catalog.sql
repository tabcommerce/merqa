-- Native catalog, content and navigation reads.

-- name: NativeProducts :many
-- Visible products by id or slug, each with its taxonomy, options, variants and stock in one round trip.
SELECT p.id, p.title, p.slug, p.product_kind, (p.status = 'draft')::boolean AS draft,
       COALESCE(p.metadata->'customization_fields','[]'::jsonb)::jsonb AS customization_fields,
       (SELECT jsonb_agg(jsonb_build_object('variant', coalesce(v.title,''),'file',f.name,'bytes',f.bytes,
         'days',d.lifetime_days,'limit',d.max_downloads,'replace',d.override_files,'multiple',d.multiple) ORDER BY d.variant_id,a.ord)
        FROM commerce.digital_assignments d CROSS JOIN LATERAL unnest(d.files) WITH ORDINALITY a(file_id,ord)
        JOIN commerce.digital_files f ON f.id=a.file_id
        LEFT JOIN commerce.product_variants v ON v.id=d.variant_id AND v.product_id=d.product_id AND v.status='publish'
        WHERE d.product_id=p.id AND (d.variant_id=0 OR v.id IS NOT NULL))::jsonb AS digital_files,
       COALESCE(p.description, '')::text AS description,
       COALESCE(p.short_description, '')::text AS short_description,
       COALESCE(p.sku, '')::text AS sku,
       COALESCE(p.regular_price::text, '')::text AS regular_price,
       COALESCE(p.sale_price::text, '')::text AS sale_price,
       COALESCE(p.manage_stock, false)::boolean AS manage_stock,
       COALESCE(p.stock_status, 'instock')::text AS stock_status,
       COALESCE(p.backorders, 'no')::text AS backorders,
       COALESCE(p.virtual, false)::boolean AS virtual,
       COALESCE(p.weight::text, '')::text AS weight,
       COALESCE(p.tax_status, 'taxable')::text AS tax_status,
       COALESCE(p.tax_class, '')::text AS tax_class,
       COALESCE(p.vendor, '')::text AS vendor,
       COALESCE(p.product_type, '')::text AS product_type,
       COALESCE(p.seo_title, '')::text AS seo_title,
       COALESCE(p.seo_description, '')::text AS seo_description,
       COALESCE(p.template_suffix, '')::text AS template_suffix,
       commerce.product_images(p.id)::jsonb AS images,
       COALESCE(p.featured, false)::boolean AS featured,
       COALESCE(p.low_stock_threshold, 0)::int AS low_stock_threshold,
       COALESCE(p.published_at, p.created_at)::timestamptz AS published_at,
       commerce.online_stock(p.id)::bigint AS stock,
       0::bigint AS held,
       COALESCE((SELECT jsonb_agg(jsonb_build_object('id', c.id, 'slug', COALESCE(c.slug, ''), 'title', COALESCE(c.title, '')) ORDER BY c.id)
                 FROM commerce.collection_products cp JOIN commerce.collections c ON c.id = cp.collection_id
                 WHERE cp.product_id = p.id AND COALESCE(c.storefront_visible, true)), '[]'::jsonb)::jsonb AS visible_collections,
       COALESCE((SELECT jsonb_agg(t.name ORDER BY t.name)
                 FROM commerce.product_tag_links l JOIN commerce.product_tags t ON t.id = l.tag_id
                 WHERE l.product_id = p.id), '[]'::jsonb)::jsonb AS tags,
       COALESCE((SELECT b.name FROM commerce.product_brand_links l JOIN commerce.product_brands b ON b.id = l.brand_id
                 WHERE l.product_id = p.id ORDER BY b.id LIMIT 1), '')::text AS brand,
       COALESCE(p.length::text, '')::text AS length, COALESCE(p.width::text, '')::text AS width, COALESCE(p.height::text, '')::text AS height,
       COALESCE((SELECT jsonb_agg(cp.collection_id ORDER BY cp.collection_id) FROM commerce.collection_products cp
                 WHERE cp.product_id = p.id), '[]'::jsonb)::jsonb AS collections,
       COALESCE((SELECT jsonb_agg(jsonb_build_object('name', o.name, 'values', commerce.option_value_names(o.id)) ORDER BY o.position NULLS LAST, o.id)
                 FROM commerce.product_options o WHERE o.product_id = p.id), '[]'::jsonb)::jsonb AS options,
       COALESCE((SELECT jsonb_agg(jsonb_build_object(
                     'id', v.id, 'title', COALESCE(v.title, ''), 'sku', COALESCE(v.sku, ''),
                     'regular_price', COALESCE(v.regular_price::text, ''), 'sale_price', COALESCE(v.sale_price::text, ''),
                     'manage_stock', COALESCE(v.manage_stock, false), 'stock_status', COALESCE(v.stock_status, 'instock'),
                     'backorders', COALESCE(v.backorders, 'no'), 'virtual', COALESCE(v.virtual, p.virtual, false),
                     'digital', coalesce(cardinality(delivery.files)>0,false),
                     'multiple', coalesce(delivery.multiple,false),
                     'weight', COALESCE(v.weight::text, ''), 'image', commerce.media_image(v.image_id), 'option_values', commerce.variant_selected_options(v.id),
                     'length', COALESCE(v.length::text, ''), 'width', COALESCE(v.width::text, ''), 'height', COALESCE(v.height::text, ''),
                     'stock', commerce.online_stock(v.id), 'held', 0)
                     ORDER BY v.position NULLS LAST, v.id)
                 FROM commerce.product_variants v
                 LEFT JOIN commerce.digital_delivery delivery ON delivery.product_id=v.product_id AND delivery.variant_id=v.id
                 WHERE v.product_id = p.id AND v.status = 'publish'), '[]'::jsonb)::jsonb AS variants
FROM commerce.products p
WHERE ((p.status = 'active' AND COALESCE(p.online_store, true))
       OR (sqlc.arg(editor_detail)::boolean AND p.status='draft'))
  AND (p.id = ANY(sqlc.arg(ids)::bigint[]) OR p.slug = ANY(sqlc.arg(slugs)::text[]))
ORDER BY p.id
LIMIT 501;

-- name: NativeConcreteOwners :many
-- The products that own the given concrete ids: a simple product's own id, or the parent of a variant.
SELECT p.id AS product_id, 0::bigint AS variant_id FROM commerce.products p
WHERE p.id = ANY(sqlc.arg(ids)::bigint[])
UNION ALL
SELECT v.product_id, v.id AS variant_id FROM commerce.product_variants v
WHERE v.id = ANY(sqlc.arg(ids)::bigint[]) AND v.status = 'publish';

-- name: NativeCollections :many
-- Storefront-visible collections by id or slug, with their visible product count.
SELECT c.id, COALESCE(c.title, '')::text AS title, COALESCE(c.slug, '')::text AS slug, COALESCE(c.description, '')::text AS description,
       commerce.media_image(c.image_id)::jsonb AS image, COALESCE(c.sort_order, 'manual')::text AS sort_order,
       COALESCE(c.seo_title, '')::text AS seo_title, COALESCE(c.seo_description, '')::text AS seo_description,
       COALESCE(c.template_suffix, '')::text AS template_suffix,
       (SELECT count(*) FROM commerce.collection_products cp JOIN commerce.products p ON p.id = cp.product_id
        WHERE cp.collection_id = c.id AND p.status = 'active' AND COALESCE(p.online_store, true))::bigint AS product_count
FROM commerce.collections c
WHERE COALESCE(c.storefront_visible, true)
  AND (c.id = ANY(sqlc.arg(ids)::bigint[]) OR c.slug = ANY(sqlc.arg(slugs)::text[]))
ORDER BY c.id LIMIT 201;

-- name: NativeContent :many
-- Published pages, blogs and articles by id, or by kind and slug.
SELECT e.id, e.kind, COALESCE(e.blog_id, 0)::bigint AS blog_id, COALESCE(e.title, '')::text AS title, COALESCE(e.slug, '')::text AS slug,
       COALESCE(e.excerpt, '')::text AS excerpt, COALESCE(e.body_html, '')::text AS body_html, COALESCE(e.author_name, '')::text AS author_name,
       commerce.media_image(e.image_id)::jsonb AS image, COALESCE(e.seo_title, '')::text AS seo_title, COALESCE(e.seo_description, '')::text AS seo_description,
       COALESCE(e.template_suffix, '')::text AS template_suffix, COALESCE(e.published_at, e.created_at)::timestamptz AS published_at,
       COALESCE((SELECT b.slug FROM commerce.content_entries b WHERE b.id = e.blog_id AND b.kind = 'blog' AND b.status = 'publish'), '')::text AS blog_slug
FROM commerce.content_entries e
WHERE e.status = 'publish'
  AND (e.id = ANY(sqlc.arg(ids)::bigint[]) OR (e.slug = sqlc.arg(slug)::text AND sqlc.arg(slug)::text <> '' AND e.kind = ANY(sqlc.arg(kinds)::text[])))
ORDER BY CASE e.kind WHEN 'page' THEN 0 WHEN 'blog' THEN 1 ELSE 2 END, e.id
LIMIT 201;

-- name: NativeBlogArticles :many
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

-- name: NativeMenus :many
SELECT m.id, COALESCE(m.handle, '')::text AS handle, COALESCE(m.title, '')::text AS title, COALESCE(m.items, '[]'::jsonb)::jsonb AS items
FROM commerce.menus m
WHERE (m.id = ANY(sqlc.arg(ids)::bigint[]) OR m.handle = ANY(sqlc.arg(handles)::text[]))
ORDER BY m.id LIMIT 51;

-- name: NativeMenuTargets :many
-- The public slugs menu items of each kind link to; an item whose target is gone or hidden has no row.
SELECT 'product'::text AS kind, p.id, p.slug::text AS slug, ''::text AS parent_slug, 0::bigint AS parent_id FROM commerce.products p
WHERE p.id = ANY(sqlc.arg(product_ids)::bigint[]) AND p.status = 'active' AND COALESCE(p.online_store, true)
UNION ALL
SELECT 'collection'::text, c.id, COALESCE(c.slug, '')::text, ''::text, 0::bigint FROM commerce.collections c
WHERE c.id = ANY(sqlc.arg(collection_ids)::bigint[]) AND COALESCE(c.storefront_visible, true)
UNION ALL
SELECT e.kind::text, e.id, COALESCE(e.slug, '')::text,
       COALESCE((SELECT b.slug FROM commerce.content_entries b WHERE b.id = e.blog_id AND b.kind = 'blog' AND b.status = 'publish'), '')::text, COALESCE(e.blog_id, 0)::bigint
FROM commerce.content_entries e
WHERE e.id = ANY(sqlc.arg(content_ids)::bigint[]) AND e.status = 'publish';

-- name: NativeMedia :many
SELECT f.id, COALESCE(f.url, '')::text AS url, COALESCE(f.alt_text, '')::text AS alt_text,
       COALESCE(f.width, 0)::int AS width, COALESCE(f.height, 0)::int AS height
FROM commerce.media_files f
WHERE f.id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY f.id LIMIT 201;

-- name: PublicMediaFile :one
-- The uploaded file a public /media/{sha256}/{filename} URL names: the row decides the object, never the path.
SELECT f.id, COALESCE(f.filename, '')::text AS filename, COALESCE(f.mime_type, '')::text AS mime_type,
       COALESCE(f.storage_key, '')::text AS storage_key, COALESCE(f.size_bytes, 0)::bigint AS size_bytes
FROM commerce.media_files f
WHERE f.sha256 = sqlc.arg(sha256)::bytea AND f.filename = sqlc.arg(filename)::text
ORDER BY f.id LIMIT 1;

-- name: NativeSitemapCounts :one
SELECT (SELECT count(*) FROM commerce.collections c WHERE COALESCE(c.storefront_visible, true))::bigint AS collections,
       (SELECT count(*) FROM commerce.content_entries e WHERE e.status = 'publish' AND e.kind = 'page')::bigint AS pages,
       (SELECT count(*) FROM commerce.content_entries e WHERE e.status = 'publish' AND e.kind IN ('article', 'blog')
         AND (e.kind <> 'article' OR EXISTS (SELECT FROM commerce.content_entries b WHERE b.id = e.blog_id AND b.kind = 'blog' AND b.status = 'publish')))::bigint AS articles;

-- name: NativeSitemapProducts :many
-- Count and slice the same eligible set. Only the requested branch runs.
WITH eligible AS NOT MATERIALIZED (
    SELECT p.id, p.slug::text AS slug, p.updated_at FROM commerce.products p
    WHERE p.status = 'active' AND COALESCE(p.online_store, true) AND p.slug <> ''
      AND (@open_catalog::boolean <> (p.id = ANY(@product_ids::bigint[])))
      AND CASE WHEN p.product_kind = 'variable' THEN EXISTS (
          SELECT FROM commerce.product_variants v WHERE v.product_id = p.id AND v.status = 'publish'
            AND NOT (v.id = ANY(@excluded_variants::bigint[]))
      ) ELSE p.regular_price >= 0 OR p.sale_price >= 0 END
)
(SELECT id, slug, updated_at, 0::bigint AS total FROM eligible WHERE NOT @summary::boolean
 ORDER BY id LIMIT @page_size::int OFFSET @start_at::bigint)
UNION ALL
SELECT 0::bigint, ''::text, now(), count(*)::bigint FROM eligible WHERE @summary::boolean HAVING @summary::boolean;

-- name: NativeSitemapCollections :many
SELECT c.id, COALESCE(c.slug, '')::text AS slug, c.updated_at FROM commerce.collections c
WHERE COALESCE(c.storefront_visible, true)
ORDER BY c.id LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::int;

-- name: NativeSitemapContent :many
SELECT e.id, e.kind, COALESCE(e.slug, '')::text AS slug, e.updated_at, COALESCE(e.blog_id, 0)::bigint AS blog_id,
       COALESCE((SELECT b.slug FROM commerce.content_entries b WHERE b.id = e.blog_id AND b.kind = 'blog'), '')::text AS blog_slug
FROM commerce.content_entries e
WHERE e.status = 'publish' AND e.kind = ANY(sqlc.arg(kinds)::text[])
         AND (e.kind <> 'article' OR EXISTS (SELECT FROM commerce.content_entries b WHERE b.id = e.blog_id AND b.kind = 'blog' AND b.status = 'publish'))
ORDER BY e.id LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(start_at)::int;

-- name: NativeDiscountRules :many
-- This lookup is read-only. A first-time guest with a valid address can
-- quote a discount without creating a profile. Only the order binds a claim.
WITH buyer AS (
 SELECT @buyer_id::bigint AS profile, lower(btrim(@billing_email::text)) AS email
), identity_match AS (
 SELECT c.discount_subject_id AS subject_id,
        CASE WHEN buyer.profile>0 THEN c.id IS NOT NULL
             ELSE buyer.email ~ '^[^@[:space:]]+@[^@[:space:]]+$' END AS identified
 FROM buyer LEFT JOIN commerce.customers c ON
 (buyer.profile>0 AND c.id=buyer.profile)
 OR (buyer.profile=0 AND c.email<>'' AND lower(c.email)=buyer.email)
)
SELECT sqlc.embed(d),coalesce(matched.first_id,0)::bigint AS code_id, matched.codes AS codes
FROM commerce.discounts d CROSS JOIN identity_match b
CROSS JOIN LATERAL (
 SELECT coalesce(array_agg(c.code ORDER BY array_position(@codes::text[],c.normalized_code),c.id),'{}')::text[] AS codes,
        (array_agg(c.id ORDER BY array_position(@codes::text[],c.normalized_code),c.id))[1] AS first_id
 FROM commerce.discount_codes c WHERE c.discount_id=d.id AND c.normalized_code=ANY(@codes::text[])
) matched
WHERE d.status='active' AND d.starts_at <= @at::timestamptz AND (d.ends_at IS NULL OR d.ends_at >= @at)
 AND (d.currency IS NULL OR d.currency = @currency::text) AND (cardinality(d.market_ids)=0 OR d.market_ids && @market_path::text[])
 AND (d.method='automatic' OR matched.first_id IS NOT NULL)
 AND (d.usage_limit IS NULL OR coalesce((SELECT u.used FROM commerce.discount_usage u WHERE u.discount_id=d.id),0)<d.usage_limit)
 AND (d.per_customer_limit IS NULL OR (b.identified AND NOT EXISTS (
 SELECT FROM commerce.discount_redemptions pending WHERE pending.discount_id=d.id AND pending.status='claimed' AND pending.identity_review)
 AND (SELECT count(*) FROM commerce.discount_redemptions r
 WHERE r.discount_id=d.id AND r.subject_id=b.subject_id AND r.status='claimed')<d.per_customer_limit))
ORDER BY d.id LIMIT 1001;

-- name: DiscountCustomerTags :one
SELECT coalesce(tags,'[]'::jsonb)::jsonb AS tags FROM commerce.customers WHERE id=$1;

-- name: DiscountCustomerHistory :one
-- Amounts from other currencies go through the recorded order-to-shop exchange rate.
WITH history AS (
 SELECT paid_at, coalesce(total_amount,0)-coalesce(refunded_total,0) AS net,
   CASE WHEN currency = @quote_currency::text THEN 1::numeric
        WHEN shop_currency = @shop_currency::text THEN (@quote_rate::text)::numeric / exchange_rate::numeric
   END AS rate
 FROM commerce.orders WHERE customer_id = @customer::bigint
), totals AS (
 SELECT count(*)::bigint AS order_count,
        coalesce(sum(round(net * rate * power(10::numeric,@decimals::integer))) FILTER (WHERE paid_at IS NOT NULL),0) AS spent,
        count(*) FILTER (WHERE paid_at IS NOT NULL AND rate IS NULL)=0 AS rates_known
 FROM history
)
SELECT order_count,
       CASE WHEN spent BETWEEN 0 AND 9223372036854775807 THEN spent::bigint ELSE 0::bigint END AS spent_minor,
       (rates_known AND spent BETWEEN 0 AND 9223372036854775807)::boolean AS complete
FROM totals;

-- name: NativeStoreLocales :one
-- The store's own locale and public name beside its markets document, for the market directory.
SELECT s.name, COALESCE((SELECT m.markets FROM store_markets m), 'null'::jsonb)::jsonb AS markets,
       COALESCE((SELECT t.currency FROM commerce.store_settings t), 'USD')::text AS currency,
       COALESCE((SELECT t.price_decimals FROM commerce.store_settings t), 2)::int AS price_decimals,
       COALESCE((SELECT t.base_country FROM commerce.store_settings t), '')::text AS base_country
FROM stores s WHERE s.singleton;

-- name: NativeProductParents :many
-- The products that own the given published variant ids.
SELECT v.id AS variant_id, v.product_id FROM commerce.product_variants v
WHERE v.id = ANY(sqlc.arg(ids)::bigint[]) AND v.status = 'publish';

-- name: NativeAvailabilityDeadline :one
-- Round down to ensure a cached page never outlives the earliest expiring reservation.
SELECT coalesce(floor(extract(epoch FROM min(expires_at))),0)::bigint AS deadline
FROM commerce.stock_holds WHERE expires_at>now();
