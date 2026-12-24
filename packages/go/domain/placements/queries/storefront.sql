-- Fetch each active release once for all matching instances, in the same
-- snapshot as the published placement list and the live theme.
-- name: ThemePackages :many
SELECT p.published,a.id,a.client_id,a.release
FROM external_app_placements p
JOIN themes t ON t.id::text=p.slot AND t.role='main'
JOIN active_app_extensions a ON EXISTS (
    SELECT FROM jsonb_array_elements(p.published) item
    WHERE item->>'installation_id'=a.id::text AND item->>'disabled' IS DISTINCT FROM 'true'
    AND (item->>'target'='theme.embed' OR
        (item->>'target'='theme.block' AND item->>'template' = @template::text)))
WHERE t.id = @theme_id::uuid;

-- Never load templates or app settings on the hosted checkout path.
-- name: CheckoutNotices :many
SELECT (a.release->'files'->>(item->>'path'))::text AS notice
FROM external_app_placements p
CROSS JOIN LATERAL jsonb_array_elements(p.published) WITH ORDINALITY AS list(item,ordinal)
JOIN active_app_extensions a ON a.id::text=item->>'installation_id'
WHERE p.slot='checkout' AND item->>'target' = @target::text
    AND item->>'disabled' IS DISTINCT FROM 'true'
    AND item->>'path' ~ '^checkout/[A-Za-z0-9][A-Za-z0-9_.-]{0,119}\.txt$'
    AND a.release->>'client_id'=a.client_id
    AND a.release->'files'->>(item->>'path') IS NOT NULL
ORDER BY ordinal;
