-- name: RedirectInit :execrows
INSERT INTO commerce.storefront_redirect_versions(source_id) VALUES($1) ON CONFLICT DO NOTHING;

-- name: RedirectLock :one
SELECT revision,last_id FROM commerce.storefront_redirect_versions WHERE source_id=$1 FOR UPDATE;

-- name: RedirectState :one
SELECT revision,last_id FROM commerce.storefront_redirect_versions WHERE source_id=$1;

-- name: RedirectSetState :exec
UPDATE commerce.storefront_redirect_versions SET revision=$2,last_id=$3 WHERE source_id=$1;

-- name: RedirectForgetExpired :exec
DELETE FROM commerce.storefront_redirect_receipts WHERE source_id=$1 AND expires_at<=statement_timestamp();

-- name: RedirectReceipt :one
SELECT intent,response FROM commerce.storefront_redirect_receipts WHERE source_id=$1 AND key=$2;

-- name: RedirectSetReceipt :exec
INSERT INTO commerce.storefront_redirect_receipts(source_id,key,intent,response,expires_at) VALUES($1,$2,$3,$4,statement_timestamp()+interval '7 days');

-- name: RedirectImportReceipts :many
SELECT key,intent FROM commerce.storefront_redirect_receipts WHERE source_id=$1 AND key=ANY(sqlc.arg(keys)::text[]);

-- name: RedirectRecordImport :exec
INSERT INTO commerce.storefront_redirect_receipts(source_id,key,intent,response,expires_at)
SELECT sqlc.arg(source_id),unnest(sqlc.arg(keys)::text[]),decode(unnest(sqlc.arg(digests)::text[]),'hex'),'{"applied":true}',statement_timestamp()+interval '7 days';

-- name: RedirectCandidates :many
SELECT id::text AS id, source_path AS source,target,kind,resource_id::text AS resource_id FROM commerce.storefront_redirects
WHERE source_id=$1 AND (source_path=ANY(sqlc.arg(paths)::text[]) OR id=ANY(sqlc.arg(ids)::bigint[]));

-- name: RedirectIncoming :many
SELECT split_part(target,'?',1)::text AS path,count(*) AS edges FROM commerce.storefront_redirects
WHERE source_id=$1 AND kind='manual' AND split_part(target,'?',1)=ANY(sqlc.arg(paths)::text[]) GROUP BY 1;

-- name: RedirectPutRows :exec
INSERT INTO commerce.storefront_redirects(source_id,id,source_path,target,kind,resource_id)
SELECT sqlc.arg(source_id),r.id,r.source,r.target,r.kind,r.resource_id
FROM jsonb_to_recordset(sqlc.arg(entries)::jsonb) AS r(id bigint,source text,target text,kind text,resource_id bigint)
ON CONFLICT(source_id,id) DO UPDATE SET source_path=excluded.source_path,target=excluded.target,kind=excluded.kind,resource_id=excluded.resource_id;

-- name: RedirectRemove :exec
DELETE FROM commerce.storefront_redirects WHERE source_id=$1 AND id=ANY(sqlc.arg(ids)::bigint[]);

-- name: RedirectPage :many
SELECT id::text AS id,source_path AS source,target,kind,resource_id::text AS resource_id FROM commerce.storefront_redirects r
WHERE source_id=sqlc.arg(source_id) AND r.id>sqlc.arg(after_id)::bigint
 AND (sqlc.arg(only_id)::bigint=0 OR r.id=sqlc.arg(only_id))
 AND (sqlc.arg(search)::text='' OR strpos(lower(source_path),lower(sqlc.arg(search)))>0 OR (kind='manual' AND strpos(lower(target),lower(sqlc.arg(search)))>0))
ORDER BY r.id LIMIT sqlc.arg(page_size)::int;

-- name: RedirectExportScopes :many
SELECT source_id,revision,last_id FROM commerce.storefront_redirect_versions
WHERE source_id>sqlc.arg(after_source)::uuid AND revision>0 ORDER BY source_id LIMIT 250;

-- name: RedirectHasStoredChain :one
SELECT EXISTS(SELECT FROM commerce.storefront_redirects r JOIN commerce.storefront_redirects dest
 ON dest.source_id=r.source_id AND dest.source_path=split_part(r.target,'?',1)
 WHERE r.source_id=$1 AND r.kind='manual');

-- name: NativeRedirectRoutes :many
-- What the storefront serves at each path, from the store's own masters and in the shapes its routes use:
-- Published resources occupy only their own public namespace.
SELECT w.path::text AS path,
       (CASE
            WHEN EXISTS (SELECT FROM commerce.products p WHERE p.slug = substring(w.path from '^/products/([^/]+)$')
                             AND p.status = 'active' AND COALESCE(p.online_store, true))
              OR EXISTS (SELECT FROM commerce.collections c WHERE c.slug = substring(w.path from '^/collections/([^/]+)$')
                             AND COALESCE(c.storefront_visible, true))
              OR EXISTS (SELECT FROM commerce.content_entries e WHERE ((e.kind = 'page' AND e.slug = substring(w.path from '^/pages/([^/]+)$'))
                             OR (e.kind = 'blog' AND e.slug = substring(w.path from '^/blogs/([^/]+)$'))) AND e.status = 'publish')
              OR EXISTS (SELECT FROM commerce.content_entries e
                             JOIN commerce.content_entries b ON b.id = e.blog_id AND b.kind = 'blog' AND b.status = 'publish'
                         WHERE e.kind = 'article' AND e.status = 'publish'
                           AND b.slug = substring(w.path from '^/blogs/([^/]+)/[^/]+$') AND e.slug = substring(w.path from '^/blogs/[^/]+/([^/]+)$'))
                THEN 'canonical'
            ELSE 'vacant'
        END)::text AS route_use
FROM unnest(sqlc.arg(paths)::text[]) AS w(path);

-- name: NativeRedirectCanonicals :many
-- Where the storefront serves each resource now, as it resolves an automatic redirect: '' when the resource
-- is gone or hidden. A content id answers by what the row is (an article under its blog, else a page or
-- blog), whichever of 'page' and 'post' the redirect names. Every asked resource has a row.
WITH wanted AS (SELECT (x.val->>'kind')::text AS kind, (x.val->>'id')::bigint AS id FROM jsonb_array_elements(sqlc.arg(resources)::jsonb) AS x(val))
SELECT w.kind, w.id,
       COALESCE(CASE
           WHEN w.kind = 'product' THEN (SELECT '/products/' || p.slug FROM commerce.products p
               WHERE p.id = w.id AND p.status = 'active' AND COALESCE(p.online_store, true) AND p.slug <> '')
           WHEN w.kind = 'merqa_collection' THEN (SELECT '/collections/' || c.slug FROM commerce.collections c
               WHERE c.id = w.id AND COALESCE(c.storefront_visible, true) AND c.slug <> '')
           WHEN w.kind IN ('page', 'post') THEN (SELECT CASE e.kind WHEN 'article' THEN '/blogs/' || b.slug || '/' || e.slug WHEN 'blog' THEN '/blogs/' || e.slug ELSE '/pages/' || e.slug END
               FROM commerce.content_entries e
               LEFT JOIN commerce.content_entries b ON b.id = e.blog_id AND b.kind = 'blog' AND b.status = 'publish' AND b.slug <> ''
               WHERE e.id = w.id AND e.status = 'publish' AND e.slug <> '')
       END, '')::text AS path
FROM wanted w;
