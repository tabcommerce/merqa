-- name: ReadPickerResources :many
WITH resources(kind,id,title,subtitle,url,image_url,dated) AS (
    SELECT 'product', p.id,p.title,p.sku,'/products/'||p.slug,commerce.product_cover_url(p.id),NULL::timestamptz
    FROM commerce.products p WHERE p.status='active' AND COALESCE(p.online_store,true)
    UNION ALL
    -- Resolve saved variant selections by ID only. Search still lists parents once.
    SELECT 'product',v.id,concat_ws(' - ',p.title,nullif(v.title,'')),v.sku,
           '/products/'||p.slug||'?variant='||v.id,coalesce(commerce.media_image(v.image_id)->>'src',commerce.product_cover_url(p.id)),NULL
    FROM commerce.product_variants v JOIN commerce.products p ON p.id=v.product_id
    WHERE @kind::text='' AND v.status='publish' AND p.status='active' AND COALESCE(p.online_store,true)
    UNION ALL
    SELECT 'collection',c.id,c.title,concat(n,CASE WHEN n=1 THEN ' product' ELSE ' products' END),'/collections/'||c.slug,commerce.media_image(c.image_id)->>'src',NULL
    FROM commerce.collections c CROSS JOIN LATERAL (
        SELECT count(*) n FROM commerce.collection_products cp WHERE cp.collection_id=c.id
) counted
    UNION ALL
    SELECT e.kind,e.id,e.title,CASE WHEN e.kind='article' THEN to_char(e.published_at,'YYYY-MM-DD') ELSE path END,path,commerce.media_image(e.image_id)->>'src',
           CASE WHEN e.kind='article' THEN e.published_at END
    FROM commerce.content_entries e LEFT JOIN commerce.content_entries b ON b.id=e.blog_id AND b.kind='blog'
    CROSS JOIN LATERAL (SELECT CASE e.kind WHEN 'page' THEN '/pages/'||e.slug WHEN 'blog' THEN '/blogs/'||e.slug ELSE '/blogs/'||b.slug||'/'||e.slug END AS path) entry_url
    WHERE e.status='publish'
    UNION ALL
    SELECT 'menu',m.id,m.title,concat(n,CASE WHEN n=1 THEN ' item' ELSE ' items' END),'','',NULL
    FROM commerce.menus m CROSS JOIN LATERAL (SELECT coalesce(jsonb_array_length(m.items),0) n) counted
    UNION ALL
    SELECT 'image',f.id,coalesce(f.name,f.filename),concat(f.width,' × ',f.height),'',coalesce(nullif(f.preview_url,''),f.url),f.created_at
    FROM commerce.media_files f WHERE f.mime_type LIKE 'image/%'
), refs AS (
    SELECT r.ref->>'kind' AS kind,r.ref->>'id' AS id,r.ord FROM jsonb_array_elements(@refs::jsonb) WITH ORDINALITY AS r(ref,ord)
)
SELECT r.kind::text,r.id::text,coalesce(r.title,'')::text AS title,coalesce(r.subtitle,'')::text AS subtitle,
       coalesce(r.url,'')::text AS url,coalesce(r.image_url,'')::text AS image_url
FROM resources r LEFT JOIN refs f ON f.kind=r.kind AND f.id=r.id::text
WHERE (@kind::text='' AND f.ord IS NOT NULL) OR (r.kind = @kind AND strpos(lower(r.title),lower(@search::text))>0)
ORDER BY f.ord,r.dated DESC NULLS LAST,r.title,r.id LIMIT @page_size::int OFFSET @page_offset::bigint;
