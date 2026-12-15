-- name: RetainCatalogMarketAssignments :exec
-- The market save holds LockNativeCatalogSettings. Preserve catalog and assignment order,
-- unknown definition fields and sparse prices; stale editors conflict only on change.
WITH revised AS (
    SELECT jsonb_agg(CASE WHEN c.item ? 'market_ids' THEN jsonb_set(c.item,'{market_ids}',(
        SELECT coalesce(jsonb_agg(m.id ORDER BY m.pos),'[]'::jsonb)
        FROM jsonb_array_elements_text(c.item->'market_ids') WITH ORDINALITY AS m(id,pos)
        WHERE m.id=ANY(sqlc.arg(keep)::text[])
)) ELSE c.item END ORDER BY c.pos) AS catalogs
    FROM commerce.catalog_settings s CROSS JOIN jsonb_array_elements(s.catalogs) WITH ORDINALITY AS c(item,pos)

)
UPDATE commerce.catalog_settings s SET catalogs=r.catalogs, version=gen_random_uuid()
FROM revised r WHERE s.catalogs<>r.catalogs;
