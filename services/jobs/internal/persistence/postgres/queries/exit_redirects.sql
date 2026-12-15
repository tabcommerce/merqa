-- name: ExitRedirectRecords :many
-- Zero is the scope header, so deleted-empty scopes need no synthetic edge.
-- Both scans use their tenant-leading keys; the merge sorts at most two pages.
SELECT page.source_id, page.id, page.revision, page.last_id, page.source, page.target, page.kind, page.resource_id
FROM (
    (SELECT v.source_id, 0::bigint AS id, v.revision, v.last_id, ''::text AS source,
            ''::text AS target, ''::text AS kind, 0::bigint AS resource_id
     FROM commerce.storefront_redirect_versions v
     WHERE v.revision > 0 AND v.source_id > @after_source::uuid
     ORDER BY v.source_id LIMIT 250)
    UNION ALL
    (SELECT r.source_id, r.id, 0::bigint AS revision, 0::bigint AS last_id, r.source_path AS source,
            r.target, r.kind, r.resource_id
     FROM commerce.storefront_redirects r JOIN commerce.storefront_redirect_versions v
       ON v.source_id = r.source_id AND v.revision > 0
     WHERE (r.source_id, r.id) > (@after_source::uuid, @after_id::bigint)
     ORDER BY r.source_id, r.id LIMIT 250)
) page
ORDER BY page.source_id, page.id LIMIT 250;
