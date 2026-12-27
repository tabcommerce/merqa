-- name: ReadContentEntries :one
WITH entries AS (
    SELECT e.*, b.title AS blog_title, b.slug AS blog_slug
    FROM commerce.content_entries e
    LEFT JOIN commerce.content_entries b ON b.kind='blog' AND b.id=e.blog_id
    WHERE e.kind=sqlc.arg(kind)
      AND (sqlc.arg(entry_id)::bigint=0 OR e.id=sqlc.arg(entry_id))
      AND (sqlc.arg(blog_id)::bigint=0 OR e.blog_id=sqlc.arg(blog_id))
      AND (sqlc.arg(status)::text='' OR e.status=sqlc.arg(status))
      AND (sqlc.arg(search)::text='' OR strpos(lower(e.title),lower(sqlc.arg(search)))>0)
), page AS (
    SELECT * FROM entries ORDER BY updated_at DESC,id DESC
    LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(page_offset)::bigint
)
SELECT (SELECT count(*) FROM entries) AS total,
    coalesce(jsonb_agg(jsonb_build_object(
        'id', id, 'title', title, 'slug', slug, 'status', status, 'excerpt', excerpt, 'content', body_html,
        'blog_id', blog_id, 'blog_title', blog_title, 'seo_title', seo_title, 'seo_description', seo_description,
        'count', CASE WHEN kind='blog' THEN (
            SELECT count(*) FROM commerce.content_entries a WHERE a.kind='article' AND a.blog_id=page.id
        ) ELSE 0 END,
        'template_suffix', template_suffix, 'version', version::text, 'modified', updated_at,
        'image_id', image_id, 'image_url', commerce.media_image(image_id)->>'src',
        'url', CASE kind WHEN 'page' THEN '/pages/'||slug WHEN 'article' THEN '/blogs/'||blog_slug||'/'||slug
                         WHEN 'blog' THEN '/blogs/'||slug END
) ORDER BY updated_at DESC,id DESC), '[]'::jsonb)::jsonb AS items FROM page;

-- name: ReadNativeMenus :one
WITH eligible AS (
    SELECT m.id, m.title, m.handle AS slug, m.version::text AS version,
           coalesce(m.items, '[]'::jsonb) AS items
    FROM commerce.menus m
    WHERE (@menu_id::bigint = 0 OR m.id = @menu_id)
      AND strpos(lower(coalesce(m.title,'')), lower(@search::text)) > 0
), page AS (
    SELECT * FROM eligible ORDER BY lower(title), id
    LIMIT @page_size::int OFFSET @page_offset::bigint
)
SELECT (SELECT count(*) FROM eligible) AS total,
       coalesce(jsonb_agg(to_jsonb(page) ORDER BY lower(title), id), '[]'::jsonb)::jsonb AS items
FROM page;

-- name: CreateNativeMenu :one
INSERT INTO commerce.menus(title,handle,items)
VALUES (@title::text,@slug::text,@items::jsonb) RETURNING id;

-- name: UpdateNativeMenu :one
UPDATE commerce.menus SET title = @title::text,handle = @slug::text,items = @items::jsonb,
    version=version+1,updated_at=now()
WHERE id = @menu_id AND version = @expected_version RETURNING version;

-- name: DeleteNativeMenu :execrows
DELETE FROM commerce.menus WHERE id = @menu_id AND version = @expected_version;

-- name: CreateContentEntry :one
INSERT INTO commerce.content_entries(kind,blog_id,title,slug,status,excerpt,body_html,image_id,seo_title,seo_description,template_suffix,published_at)
SELECT @kind::text,nullif((e->>'blog_id')::bigint,0),e->>'title',e->>'slug',e->>'status',e->>'excerpt',e->>'content',
       nullif(@image_id::bigint,0),e->>'seo_title',e->>'seo_description',e->>'template_suffix',CASE WHEN e->>'status'='publish' THEN now() END
FROM (SELECT @entry::jsonb AS e) input RETURNING id;

-- name: UpdateContentEntry :execrows
UPDATE commerce.content_entries c SET blog_id=CASE WHEN e ? 'blog_id' THEN nullif((e->>'blog_id')::bigint,0) ELSE c.blog_id END,
    title=e->>'title',slug=e->>'slug',status=e->>'status',excerpt=e->>'excerpt',body_html=e->>'content',image_id = nullif(@image_id::bigint,0),
    seo_title=coalesce(e->>'seo_title',c.seo_title),seo_description=coalesce(e->>'seo_description',c.seo_description),
    template_suffix=coalesce(e->>'template_suffix',c.template_suffix),version=c.version+1,updated_at=now(),
    published_at=CASE WHEN e->>'status'='publish' THEN coalesce(c.published_at,now()) ELSE c.published_at END
FROM (SELECT @entry::jsonb AS e) input
WHERE c.kind = @kind AND c.id = @entry_id AND c.version = @expected_version;

-- name: HasContentBlog :one
SELECT EXISTS(SELECT FROM commerce.content_entries WHERE id = @blog_id AND kind='blog') AS present;

-- name: HasBlogArticles :one
SELECT EXISTS(SELECT FROM commerce.content_entries WHERE blog_id = @blog_id::bigint AND kind='article') AS present;

-- name: LockContentEntry :one
SELECT version FROM commerce.content_entries WHERE kind = @kind AND id = @entry_id FOR UPDATE;

-- name: DeleteContentEntry :execrows
DELETE FROM commerce.content_entries WHERE kind = @kind AND id = @entry_id AND version = @expected_version;

-- name: ReadCatalogContent :one
WITH items AS (
    SELECT c.id,c.title,c.slug,c.description,c.image_id,c.version,c.updated_at,c.seo_title,c.seo_description,c.template_suffix,
        jsonb_strip_nulls(jsonb_build_object('mode',c.mode,'storefront_visible',coalesce(c.storefront_visible,false),
          'sort_order',coalesce(c.sort_order,'title_asc'),'rules',c.rules,'sources',c.sources,'product_ids',
          (SELECT coalesce(jsonb_agg(l.product_id ORDER BY l.position,l.product_id),'[]') FROM commerce.collection_products l WHERE l.collection_id=c.id AND l.manual))) AS collection,
        (SELECT count(*) FROM commerce.collection_products l WHERE l.collection_id=c.id) AS count
    FROM commerce.collections c WHERE @kind::text='collections'
    UNION ALL SELECT b.id,b.name,b.slug,b.description,b.image_id,b.version,b.updated_at,'','','',NULL,
       (SELECT count(*) FROM commerce.product_brand_links l WHERE l.brand_id=b.id)
    FROM commerce.product_brands b WHERE @kind='brands'
    UNION ALL SELECT t.id,t.name,t.slug,t.description,NULL,t.version,t.updated_at,'','','',NULL,
       (SELECT count(*) FROM commerce.product_tag_links l WHERE l.tag_id=t.id)
    FROM commerce.product_tags t WHERE @kind='tags'
), filtered AS (
    SELECT * FROM items WHERE (@entry_id::bigint=0 OR id = @entry_id) AND strpos(lower(title),lower(@search::text))>0
), page AS (
    SELECT * FROM filtered ORDER BY lower(title),id LIMIT @page_size::int OFFSET @page_offset::bigint
)
SELECT (SELECT count(*) FROM filtered) AS total,coalesce(jsonb_agg(jsonb_build_object('id',id,'title',title,'slug',slug,'content',description,
    'image_id',image_id,'image_url',commerce.media_image(image_id)->>'src','version',version::text,'modified',updated_at,
    'count',count,'status','publish','url',CASE WHEN @kind='collections' THEN '/collections/'||slug ELSE '' END,
    'collection',collection,'seo_title',seo_title,'seo_description',seo_description,'template_suffix',template_suffix)
    ORDER BY lower(title),id),'[]'::jsonb)::jsonb AS entries FROM page;

-- name: CreateAdminCollection :one
INSERT INTO commerce.collections(title,slug,description,image_id,mode,storefront_visible,sort_order,sources,rules,seo_title,seo_description,template_suffix)
SELECT e->>'title',e->>'slug',e->>'content',nullif(@image_id::bigint,0),c->>'mode',(c->>'storefront_visible')::bool,c->>'sort_order',
    c->'sources',c->'rules',e->>'seo_title',e->>'seo_description',e->>'template_suffix'
FROM (SELECT @entry::jsonb AS e,@settings::jsonb AS c) input RETURNING id;

-- name: UpdateAdminCollection :execrows
UPDATE commerce.collections SET title=e->>'title',slug=e->>'slug',description=e->>'content',image_id = nullif(@image_id::bigint,0),mode=c->>'mode',
    storefront_visible=(c->>'storefront_visible')::bool,sort_order=c->>'sort_order',sources=c->'sources',rules=c->'rules',
    seo_title=coalesce(e->>'seo_title',seo_title),seo_description=coalesce(e->>'seo_description',seo_description),
    template_suffix=coalesce(e->>'template_suffix',template_suffix),version=version+1,updated_at=now()
FROM (SELECT @entry::jsonb AS e,@settings::jsonb AS c) input WHERE id = @id AND version = @version;

-- name: CountExistingNativeProducts :one
SELECT count(*) FROM commerce.products WHERE id=ANY(@ids::bigint[]);

-- name: DeleteAdminCollection :execrows
DELETE FROM commerce.collections WHERE id = @id AND version = @version;

-- name: CatalogTermConflicts :one
WITH terms AS (
    SELECT id, name, slug FROM commerce.product_brands WHERE @kind::text='brands'
    UNION ALL
    SELECT id, name, slug FROM commerce.product_tags WHERE @kind::text='tags'
)
SELECT coalesce(bool_or(lower(trim(name))=lower(@title::text)),false)::boolean AS name_taken,
       coalesce(bool_or(slug = @slug::text),false)::boolean AS slug_taken
FROM terms WHERE id <> @entry_id::bigint;

-- name: CreateAdminBrand :one
INSERT INTO commerce.product_brands(name,slug,description,image_id)
VALUES(@title::text,@slug::text,@description::text,nullif(@image_id::bigint,0)) RETURNING id;

-- name: UpdateAdminBrand :execrows
UPDATE commerce.product_brands SET name = @title::text,slug = @slug::text,description = @description::text,
    image_id = nullif(@image_id::bigint,0),
    version=version+1,updated_at=now() WHERE id = @id AND version = @version;

-- name: DeleteAdminBrand :execrows
DELETE FROM commerce.product_brands WHERE id = @id AND version = @version;

-- name: CreateAdminTag :one
INSERT INTO commerce.product_tags(name,slug,description)
VALUES(@title::text,@slug::text,@description::text) RETURNING id;

-- name: UpdateAdminTag :execrows
UPDATE commerce.product_tags SET name = @title::text,slug = @slug::text,description = @description::text,
    version=version+1,updated_at=now() WHERE id = @id AND version = @version;

-- name: DeleteAdminTag :execrows
DELETE FROM commerce.product_tags WHERE id = @id AND version = @version;

-- name: ReadBlogSettings :one
SELECT coalesce((s.checkout_settings#>>'{blog,page_id}')::bigint,0)::bigint AS page_id,
       coalesce((s.checkout_settings#>>'{blog,home_page_id}')::bigint,0)::bigint AS home_page_id,
       coalesce('/pages/'||e.slug,'')::text AS url
FROM commerce.store_settings s LEFT JOIN commerce.content_entries e ON e.kind='page' AND e.status='publish'
 AND e.id=(s.checkout_settings#>>'{blog,page_id}')::bigint;

-- name: SaveBlogSettings :execrows
UPDATE commerce.store_settings s SET checkout_settings=jsonb_set(coalesce(s.checkout_settings,'{}'::jsonb),'{blog}',
 jsonb_build_object('page_id',@page_id::bigint,'home_page_id',@home_id::bigint)),updated_at=now(),version=version+1
WHERE (SELECT count(*) FROM commerce.content_entries e WHERE e.kind='page' AND e.status='publish' AND e.id IN (@page_id,@home_id))=2;

-- name: OtherContentSlugExists :one
SELECT EXISTS (
  SELECT FROM commerce.content_entries
  WHERE kind = @kind::text AND slug = @slug::text AND id <> @target_id::bigint
    AND blog_id IS NOT DISTINCT FROM nullif(@blog::bigint, 0)
)::boolean;
