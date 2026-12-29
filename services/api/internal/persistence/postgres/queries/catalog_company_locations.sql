-- name: CatalogCompanyLocationCounts :many
SELECT catalog_id, count(*) AS total
FROM commerce.company_catalog_assignments
GROUP BY catalog_id;

-- name: CountCatalogCompanyLocations :one
SELECT count(*) FROM commerce.company_catalog_assignments WHERE catalog_id = @catalog_id::text;

-- name: ListCatalogCompanyLocations :many
SELECT l.id::text AS id, c.id::text AS company_id, c.name AS company, l.name, l.revision::text AS revision,
       commerce.company_catalog_ids(l.purchasing)::text[] AS catalog_ids
FROM commerce.company_records l
JOIN commerce.company_records c ON c.id = l.parent_id
WHERE l.id > @after_id::bigint
  AND (NOT @assigned_only::boolean OR EXISTS (
        SELECT FROM commerce.company_catalog_assignments a
        WHERE a.catalog_id = @catalog_id::text AND a.location_id = l.id
      ))
  AND (@query::text = '' OR strpos(lower(c.name),lower(@query)) > 0 OR strpos(lower(l.name),lower(@query)) > 0
       OR strpos(lower(c.external_id),lower(@query)) > 0 OR strpos(lower(l.external_id),lower(@query)) > 0)
ORDER BY l.id
LIMIT @page_size::integer;

-- name: LockCatalogCompanyLocations :many
SELECT l.id, l.revision::text AS revision, commerce.company_catalog_ids(l.purchasing)::text[] AS catalog_ids
FROM commerce.company_records l
WHERE l.parent_id IS NOT NULL AND l.id = ANY(@ids::bigint[])
ORDER BY l.id FOR UPDATE;

-- Preserve every other purchasing field, even those unknown to this version.
-- name: SetCompanyLocationCatalogs :execrows
UPDATE commerce.company_records l
SET purchasing = l.purchasing || jsonb_build_object('catalog',coalesce(p.catalog_ids[1],''),'catalog_ids',p.catalog_ids),
    revision = l.revision + 1
FROM jsonb_to_recordset(@patches::jsonb) AS p(id bigint, catalog_ids text[])
WHERE l.id = p.id AND l.parent_id IS NOT NULL;

-- name: CatalogCompanyVersion :one
SELECT s.version FROM commerce.catalog_settings s
WHERE EXISTS (SELECT FROM commerce.catalogs c WHERE c.catalog_id = @catalog_id::text);
