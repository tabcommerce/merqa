-- name: LockTranslationFields :exec
-- A store-wide transaction lock covers absent rows, slug claims across sparse
-- contexts, and pristine restore. It does not lock stores/connection rows.
SELECT pg_advisory_xact_lock(hashtextextended(CAST((SELECT store_id FROM public.store_identity)::uuid AS text), 1967));

-- name: LockPageTranslationContent :one
-- The published page whose title is translated, read from the store's own content and pinned through the
-- write: the title is the translation's source text.
SELECT coalesce(e.title, '')::text AS title FROM commerce.content_entries e
WHERE e.id = @object_id AND e.kind = 'page' AND e.status = 'publish'
FOR SHARE;

-- name: LockPageTranslationDirectory :one
-- The already-applied directory supplies only allowed target languages here,
-- never field values, market overrides, or product/collection visibility.
SELECT directory FROM store_runtime WHERE directory_revision > 0 AND directory IS NOT NULL
FOR SHARE;

-- name: ListPageTitles :many
-- Apply filtering and pagination before joining the exact locale-only override. Translations are the
-- store's own: source_id is the store's native source, the rows Storefront projects.
WITH pages AS (
  SELECT e.id AS entity_id, coalesce(e.title, '')::text AS title
  FROM commerce.content_entries e
  WHERE e.kind = 'page' AND e.status = 'publish'
    AND (@search::text = '' OR strpos(lower(coalesce(e.title, '')),lower(@search)) > 0)
  ORDER BY e.id LIMIT @page_size::integer OFFSET @start_at::bigint
)
SELECT p.entity_id, p.title, coalesce(t.source_digest, '')::text AS accepted_digest
FROM pages p LEFT JOIN commerce.translation_fields t
  ON t.object_type = 'page' AND t.object_id = p.entity_id
  AND t.market_id = '' AND t.locale = @locale AND t.field = 'title' AND t.value <> ''
ORDER BY p.entity_id;

-- name: GetTranslationField :one
SELECT value, source_digest, revision FROM commerce.translation_fields
WHERE object_type = @object_type AND object_id = @object_id
  AND market_id = @market_id AND locale = @locale AND field = @field;

-- name: PutTranslationField :exec
-- The caller holds LockTranslationFields for this store. Update an existing translation regardless
-- of its original import source; new rows use the store identity in the transitional source column.
WITH updated AS (
 UPDATE commerce.translation_fields SET value = @value, source_digest = @source_digest, revision = @revision
 WHERE object_type = @object_type AND object_id = @object_id
   AND market_id = @market_id AND locale = @locale AND field = @field
 RETURNING 1
)
INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
SELECT (SELECT store_id FROM public.store_identity),@object_type,@object_id,@market_id,@locale,@field,@value,@source_digest,@revision
WHERE NOT EXISTS (SELECT FROM updated);

-- name: TranslationSlugClaimed :one
SELECT EXISTS (SELECT 1 FROM commerce.translation_fields
  WHERE object_type = @object_type AND field='slug'
    AND value = @value AND value <> '' AND object_id <> @object_id
    AND (market_id='' OR @market_id::text='' OR market_id = @market_id)
    AND (locale='' OR @locale::text='' OR locale = @locale))::boolean;

-- name: ExportTranslationGroups :many
-- The (source, object type) groups in the member's order: bytewise, whatever the database's collation.
SELECT source_id,object_type FROM commerce.translation_fields GROUP BY source_id,object_type
ORDER BY source_id,object_type COLLATE "C";

-- name: ExportTranslationPage :many
-- One page of a group, after the given key. The equalities and the object_id bound walk the primary key in
-- object_id order, so a page costs its own rows; the bytewise order within an object is a sort of that
-- object's few rows. (A row comparison over COLLATE "C" columns alone cannot use the index and re-sorted the
-- table for every page.) A page ends after 1000 rows or once it holds 4 MiB of values, whichever is first.
SELECT p.source_id,p.object_type,p.object_id,p.market_id,p.locale,p.field,p.value,p.source_digest,p.revision FROM (
 SELECT t.source_id,t.object_type,t.object_id,t.market_id,t.locale,t.field,t.value,t.source_digest,t.revision,
  (sum(octet_length(t.value)) OVER (ORDER BY t.object_id,t.market_id COLLATE "C",t.locale COLLATE "C",t.field COLLATE "C" ROWS UNBOUNDED PRECEDING)
   - octet_length(t.value))::bigint AS preceding
 FROM commerce.translation_fields t
 WHERE t.source_id = @source_id::uuid AND t.object_type = @object_type::text AND t.object_id >= @after_id::bigint
  AND (t.object_id,t.market_id COLLATE "C",t.locale COLLATE "C",t.field COLLATE "C") > (@after_id::bigint,@after_market::text,@after_locale::text,@after_field::text)
 ORDER BY t.object_id,t.market_id COLLATE "C",t.locale COLLATE "C",t.field COLLATE "C" LIMIT 1000) p
WHERE p.preceding < 4194304
ORDER BY p.object_id,p.market_id COLLATE "C",p.locale COLLATE "C",p.field COLLATE "C";

-- name: HasTranslationFields :one
SELECT EXISTS (SELECT 1 FROM commerce.translation_fields)::boolean;

-- name: RestoreTranslationBatch :exec
-- Restored fields become the target store's own, whatever source the archive recorded: Storefront and the
-- Admin read one source per store.
INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
SELECT @source_id::uuid,r.object_type,r.object_id,r.market_id,r.locale,r.field,r.value,r.source_digest,r.revision
FROM jsonb_to_recordset(@field_rows::jsonb) r(source_id uuid,object_type text,object_id bigint,market_id text,locale text,field text,value text,source_digest text,revision uuid);

-- name: HasOverlappingTranslationSlugs :one
SELECT EXISTS (SELECT 1 FROM commerce.translation_fields a JOIN commerce.translation_fields b
  ON a.object_type=b.object_type AND a.value=b.value AND a.object_id < b.object_id
  AND (a.market_id='' OR b.market_id='' OR a.market_id=b.market_id) AND (a.locale='' OR b.locale='' OR a.locale=b.locale)
  WHERE a.field='slug' AND b.field='slug' AND a.value<>'')::boolean;

-- name: UpsertImportTranslations :exec
INSERT INTO commerce.translation_fields(source_id, object_type, object_id, market_id, locale, field, value, source_digest, revision)
SELECT (SELECT store_id FROM public.store_identity), r.object_type, r.object_id, '', r.locale, r.field, r.value, r.source_digest, gen_random_uuid()
FROM jsonb_to_recordset(@field_rows::jsonb) r(object_type text, object_id bigint, locale text, field text, value text, source_digest text)
ON CONFLICT (object_type, object_id, market_id, locale, field) DO UPDATE
SET value = excluded.value, source_digest = excluded.source_digest, revision = excluded.revision
WHERE (translation_fields.value, translation_fields.source_digest) IS DISTINCT FROM (excluded.value, excluded.source_digest);

-- name: DeleteObjectTranslations :exec
DELETE FROM commerce.translation_fields WHERE object_type = @object_type AND object_id = @object_id;

-- name: ImportCategoryReceipts :many
SELECT category_id,collection_id FROM commerce.conversion_receipts WHERE source_id = @source_id AND category_id=ANY(@ids::bigint[]);

-- name: CatalogEditorFields :many
-- Page objects before expanding their fields. Lock the selected source rows through the edit.
WITH products AS (
 SELECT id,title,''::text AS subtitle,jsonb_build_object('title',title,'description',description,'short_description',short_description,
 'seo_title',seo_title,'seo_description',seo_description,'slug',slug) AS sources
 FROM commerce.products WHERE @kind::text='product' AND (@id::bigint=0 OR id = @id)
 AND strpos(lower(title),lower(@search::text))>0 ORDER BY id LIMIT @size::int OFFSET @start_at::bigint FOR SHARE
), collections AS (
 SELECT id,coalesce(title,'') AS title,''::text AS subtitle,jsonb_build_object('title',title,'description',description,'slug',slug) AS sources
 FROM commerce.collections WHERE @kind='merqa_collection' AND (@id=0 OR id = @id)
 AND strpos(lower(coalesce(title,'')),lower(@search))>0 ORDER BY id LIMIT @size OFFSET @start_at FOR SHARE
), posts AS (
 SELECT id,coalesce(title,'') AS title,''::text AS subtitle,jsonb_build_object('title',title,'content',body_html,'excerpt',excerpt,'slug',slug) AS sources
 FROM commerce.content_entries WHERE @kind='post' AND kind='article' AND (@id=0 OR id = @id)
 AND strpos(lower(coalesce(title,'')),lower(@search))>0 ORDER BY id LIMIT @size OFFSET @start_at FOR SHARE
), images AS (
 SELECT id,coalesce(nullif(name,''),filename,'') AS title,''::text AS subtitle,jsonb_build_object('alt',alt_text) AS sources
 FROM commerce.media_files WHERE @kind='image' AND mime_type LIKE 'image/%' AND (@id=0 OR id = @id)
 AND strpos(lower(coalesce(nullif(name,''),filename,'')),lower(@search))>0 ORDER BY id LIMIT @size OFFSET @start_at FOR SHARE
), menu_items AS (
 SELECT commerce.translation_child_id(m.id,i->>'key') AS id,i->>'title' AS title,coalesce(m.title,m.handle,'') AS subtitle,jsonb_build_object('title',i->>'title') AS sources
 FROM commerce.menus m CROSS JOIN LATERAL commerce.translation_menu_items(m.items) i
 WHERE @kind='menu_item' AND (@id=0 OR commerce.translation_child_id(m.id,i->>'key') = @id)
 AND strpos(lower(i->>'title'),lower(@search))>0 ORDER BY 1 LIMIT @size OFFSET @start_at FOR SHARE OF m
), terms AS (
 SELECT termsrc.id AS id,termsrc.name AS title,concat_ws(' / ',p.title,o.name) AS subtitle,jsonb_build_object('name',termsrc.name) AS sources
 FROM commerce.product_options o JOIN commerce.products p ON p.id=o.product_id JOIN commerce.product_option_values termsrc ON termsrc.option_id=o.id
 WHERE @kind='product_option_value' AND (@id=0 OR termsrc.id = @id)
 AND strpos(lower(termsrc.name),lower(@search))>0 ORDER BY 1 LIMIT @size OFFSET @start_at FOR SHARE OF termsrc
), option_names AS (
 SELECT o.id,o.name AS title,p.title AS subtitle,jsonb_build_object('name',o.name) AS sources
 FROM commerce.product_options o JOIN commerce.products p ON p.id=o.product_id
 WHERE @kind='product_option' AND (@id=0 OR o.id = @id)
 AND strpos(lower(o.name),lower(@search))>0 ORDER BY o.id LIMIT @size OFFSET @start_at FOR SHARE OF o
),
field_names AS (
 SELECT d.id,d.name AS title,concat_ws(' / ',d.owner_type,d.namespace||'.'||d.key) AS subtitle,jsonb_build_object('name',d.name) AS sources
 FROM commerce.native_field_definitions d WHERE d.external_app_id IS NULL AND @kind='metafield_definition' AND d.owner_type IN ('product','variant')
 AND (@id=0 OR d.id = @id) AND strpos(lower(d.name),lower(@search))>0 ORDER BY d.id LIMIT @size OFFSET @start_at FOR SHARE OF d
), field_labels AS (
 SELECT DISTINCT commerce.translation_child_id(d.id,x.val) AS id,x.val AS title,
 concat_ws(' / ',d.owner_type,d.namespace||'.'||d.key) AS subtitle,jsonb_build_object('label',x.val) AS sources
 FROM commerce.native_field_definitions d JOIN commerce.native_metafield_documents m ON m.owner_type=d.owner_type
 CROSS JOIN LATERAL (SELECT m.values_json->d.namespace->d.key AS raw) item
 CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(item.raw)='array' THEN item.raw ELSE jsonb_build_array(item.raw) END) x(val)
 WHERE m.source_id=(SELECT store_id FROM public.store_identity) AND d.public_read AND d.owner_type IN ('product','variant')
 AND d.value_type IN ('single_line_text_field','number_integer','number_decimal','boolean') AND x.val IS NOT NULL
 AND @kind='metafield_value' AND (@id=0 OR commerce.translation_child_id(d.id,x.val) = @id)
 AND strpos(lower(x.val),lower(@search))>0 ORDER BY 1 LIMIT @size OFFSET @start_at
), objects AS (
 SELECT * FROM field_names UNION ALL SELECT * FROM option_names UNION ALL SELECT * FROM field_labels UNION ALL SELECT * FROM products UNION ALL SELECT * FROM collections UNION ALL SELECT * FROM posts
 UNION ALL SELECT * FROM images UNION ALL SELECT * FROM menu_items UNION ALL SELECT * FROM terms
)
SELECT o.id,o.title::text AS title,o.subtitle::text AS subtitle,f.key::text AS field,coalesce(f.value,'')::text AS source,
 coalesce(t.value,'')::text AS value,coalesce(t.source_digest,'')::text AS digest,coalesce(t.revision::text,'')::text AS revision
FROM objects o CROSS JOIN LATERAL jsonb_each_text(o.sources) f(key,value)
LEFT JOIN commerce.translation_fields t ON t.object_type = @kind AND t.object_id=o.id
 AND t.market_id='' AND t.locale = @locale AND t.field=f.key
ORDER BY o.id,f.key COLLATE "C";

-- name: ImportSlugUsesNativeRoute :one
WITH slugs AS (
 SELECT r->>'object_type' AS object_type,(r->>'object_id')::bigint AS object_id,r->>'value' AS value FROM jsonb_array_elements(@field_rows::jsonb) r
 WHERE r->>'field'='slug' AND r->>'value'<>''
)
SELECT EXISTS (
 SELECT FROM slugs r JOIN commerce.products p ON r.object_type='product' AND p.slug=r.value AND p.id<>r.object_id
 UNION ALL SELECT FROM slugs r JOIN commerce.collections c ON r.object_type='merqa_collection' AND c.slug=r.value AND c.id<>r.object_id
 UNION ALL SELECT FROM slugs r JOIN commerce.content_entries e ON ((r.object_type='page' AND e.kind='page') OR (r.object_type='post' AND e.kind='article')) AND e.slug=r.value AND e.id<>r.object_id
)::boolean;

-- name: PinImportObjects :one
-- A deletion racing an import either cleans the new rows or wins the parent lock first.
WITH targets AS (
 SELECT DISTINCT r->>'object_type' AS kind,(r->>'object_id')::bigint AS id
 FROM jsonb_array_elements(@field_rows::jsonb) r
), products AS (
 SELECT p.id FROM commerce.products p JOIN targets t ON t.id=p.id AND t.kind='product' ORDER BY p.id FOR KEY SHARE OF p
), variants AS (
 SELECT v.id FROM commerce.product_variants v JOIN targets t ON t.id=v.id AND t.kind='product_variant' ORDER BY v.id FOR KEY SHARE OF v
), collections AS (
 SELECT c.id FROM commerce.collections c JOIN targets t ON t.id=c.id AND t.kind='merqa_collection' ORDER BY c.id FOR KEY SHARE OF c
), pages AS (
 SELECT e.id FROM commerce.content_entries e JOIN targets t ON t.id=e.id AND ((t.kind='page' AND e.kind='page') OR (t.kind='post' AND e.kind='article')) ORDER BY e.id FOR KEY SHARE OF e
), images AS (
 SELECT f.id FROM commerce.media_files f JOIN targets t ON t.id=f.id AND t.kind='image'
 WHERE f.mime_type LIKE 'image/%' ORDER BY f.id FOR KEY SHARE OF f
), menu_items AS (
 SELECT t.id FROM commerce.menus m CROSS JOIN LATERAL commerce.translation_menu_items(m.items) i
 JOIN targets t ON t.kind='menu_item' AND t.id=commerce.translation_child_id(m.id,i->>'key') ORDER BY m.id FOR SHARE OF m
), terms AS (
 SELECT t.id FROM commerce.product_options o JOIN commerce.product_option_values termsrc ON termsrc.option_id=o.id
 JOIN targets t ON t.kind='product_option_value' AND t.id=termsrc.id ORDER BY o.id FOR SHARE OF termsrc
), option_names AS (
 SELECT o.id FROM commerce.product_options o JOIN targets t ON t.kind='product_option' AND t.id=o.id ORDER BY o.id FOR SHARE OF o
), field_names AS (
 SELECT d.id FROM commerce.native_field_definitions d JOIN targets t ON t.id=d.id AND t.kind='metafield_definition'
 WHERE d.external_app_id IS NULL AND d.owner_type IN ('product','variant') ORDER BY d.id FOR SHARE OF d
), field_labels AS (
 SELECT t.id FROM targets t WHERE t.kind='metafield_value' AND EXISTS (
 SELECT 1
 FROM commerce.native_field_definitions d JOIN commerce.native_metafield_documents m ON m.owner_type=d.owner_type
 CROSS JOIN LATERAL (SELECT m.values_json->d.namespace->d.key AS raw) item
 CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(item.raw)='array' THEN item.raw ELSE jsonb_build_array(item.raw) END) x(val)
 WHERE m.source_id=(SELECT store_id FROM public.store_identity) AND d.public_read AND d.owner_type IN ('product','variant')
 AND d.value_type IN ('single_line_text_field','number_integer','number_decimal','boolean') AND x.val IS NOT NULL
 AND commerce.translation_child_id(d.id,x.val)=t.id FOR SHARE OF d,m)
)
SELECT ((SELECT count(*) FROM targets) = (SELECT count(*) FROM products)+(SELECT count(*) FROM variants)+
 (SELECT count(*) FROM collections)+(SELECT count(*) FROM pages)+(SELECT count(*) FROM images)+
 (SELECT count(*) FROM menu_items)+(SELECT count(*) FROM terms)+(SELECT count(*) FROM option_names)+(SELECT count(*) FROM field_names)+(SELECT count(*) FROM field_labels))::boolean;
