-- name: ExitRedirectTargetPristine :one
SELECT EXISTS (SELECT FROM stores s WHERE NOT EXISTS (SELECT FROM commerce.storefront_redirect_versions v));

-- name: RestoreExitRedirectScope :exec
INSERT INTO commerce.storefront_redirect_versions (source_id, revision, last_id)
VALUES (@source_id, @revision, @last_id);

-- name: RestoreExitRedirectRows :execrows
INSERT INTO commerce.storefront_redirects (source_id, id, source_path, target, kind, resource_id)
SELECT @source_id, r.id, r.source, r.target, r.kind, r.resource_id
FROM jsonb_to_recordset(@entries::jsonb) AS r(id bigint, source text, target text, kind text, resource_id bigint);

-- name: ExitRedirectHasChain :one
SELECT EXISTS (SELECT FROM commerce.storefront_redirects r JOIN commerce.storefront_redirects dest
    ON dest.source_id = r.source_id AND dest.source_path = split_part(r.target, '?', 1)
    WHERE r.source_id = @source_id AND r.kind = 'manual');
