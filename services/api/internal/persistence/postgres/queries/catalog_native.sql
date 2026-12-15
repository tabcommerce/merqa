-- name: EnsureNativeCatalogSettings :exec
-- A store's catalog settings exist from its first catalog read or write: no catalogs, at a first version.
INSERT INTO commerce.catalog_settings (singleton) VALUES (true)
ON CONFLICT (singleton) DO NOTHING;

-- name: LockNativeCatalogSettings :one
-- First read of every catalog write transaction (READ COMMITTED): the settings row is the lock that
-- serializes partial price patches, catalog removal and a market save's reconciliation.
SELECT s.version, s.catalogs FROM commerce.catalog_settings s
 FOR NO KEY UPDATE;

-- name: GetNativeCatalogSettings :one
SELECT s.version, s.catalogs FROM commerce.catalog_settings s
;

-- name: ReplaceNativeCatalogSettings :one
-- Replaces the catalog definitions when the settings are still at the version the client read, and removes
-- the prices of the catalogs that are gone. An unchanged list keeps its version; no row is a stale version.
WITH prior AS (
    SELECT s.version, s.catalogs FROM commerce.catalog_settings s
    WHERE s.version = sqlc.arg(expected_version)
), saved AS (
    UPDATE commerce.catalog_settings s SET version = gen_random_uuid(), catalogs = sqlc.arg(catalogs)::jsonb
    FROM prior WHERE s.version = prior.version
      AND prior.catalogs <> sqlc.arg(catalogs)::jsonb RETURNING s.version
), removed AS (
    DELETE FROM commerce.catalog_prices p USING saved WHERE p.catalog_id IN (SELECT c->>'id' FROM prior CROSS JOIN jsonb_array_elements(prior.catalogs) c
                           EXCEPT SELECT c->>'id' FROM jsonb_array_elements(sqlc.arg(catalogs)::jsonb) c)
)
SELECT version FROM saved UNION ALL SELECT version FROM prior WHERE catalogs = sqlc.arg(catalogs)::jsonb;

-- name: GetNativeCatalogPrices :many
SELECT p.concrete_id, p.price, p.compare_at_price, p.quantity_prices FROM commerce.catalog_prices p
WHERE p.catalog_id = sqlc.arg(catalog_id) AND p.concrete_id = ANY(sqlc.arg(ids)::bigint[]) ORDER BY p.concrete_id;

-- name: PatchNativeCatalogPrices :one
-- The caller validates the bounded batch and holds LockNativeCatalogSettings. Omitted fields are unchanged;
-- an all-empty result removes the sparse row. Return the unchanged settings version even when every patch
-- was a no-op; no row when the version is stale or the catalog is gone.
WITH policy AS (
    SELECT s.version FROM commerce.catalog_settings s
    WHERE s.version = sqlc.arg(expected_version) AND EXISTS (
        SELECT FROM jsonb_array_elements(s.catalogs) c WHERE c->>'id' = sqlc.arg(catalog_id)::text)
), changes AS (
    SELECT (item->>'product_id')::bigint AS concrete_id,
        p.price AS old_price, p.compare_at_price AS old_compare, p.quantity_prices AS old_tiers,
        CASE WHEN item ? 'price' THEN item->>'price' ELSE p.price END AS price,
        CASE WHEN item ? 'compare_at_price' THEN item->>'compare_at_price' ELSE p.compare_at_price END AS compare_at_price,
        coalesce(item->'quantity_prices', p.quantity_prices, '[]'::jsonb) AS quantity_prices
    FROM policy CROSS JOIN jsonb_array_elements(sqlc.arg(prices)::jsonb) item
    LEFT JOIN commerce.catalog_prices p ON p.catalog_id = sqlc.arg(catalog_id) AND p.concrete_id = (item->>'product_id')::bigint
), written AS (
    INSERT INTO commerce.catalog_prices AS p (catalog_id, concrete_id, price, compare_at_price, quantity_prices)
    SELECT sqlc.arg(catalog_id), c.concrete_id, c.price, c.compare_at_price, c.quantity_prices FROM changes c
    WHERE (c.price IS NOT NULL OR c.compare_at_price IS NOT NULL OR c.quantity_prices <> '[]') AND
        (c.price, c.compare_at_price, c.quantity_prices) IS DISTINCT FROM (c.old_price, c.old_compare, c.old_tiers)
    ON CONFLICT (catalog_id, concrete_id) DO UPDATE SET
        price = excluded.price, compare_at_price = excluded.compare_at_price, quantity_prices = excluded.quantity_prices
), cleared AS (
    DELETE FROM commerce.catalog_prices p USING changes c WHERE p.catalog_id = sqlc.arg(catalog_id) AND p.concrete_id = c.concrete_id
      AND c.price IS NULL AND c.compare_at_price IS NULL AND c.quantity_prices = '[]'
)
SELECT version FROM policy;

-- name: NativeCatalogEditorItems :many
-- The store's own products and variants a price list names by id (a product and its variants share one id
-- sequence): active products, and the published variants of active products with their product's title.
SELECT p.id AS entity_id, 0::bigint AS parent_id, COALESCE(p.sku, '')::text AS sku, p.title::text AS product,
       ''::text AS variant, p.product_kind::text AS kind
FROM commerce.products p
WHERE p.status = 'active' AND p.id = ANY(sqlc.arg(ids)::bigint[])
UNION ALL
SELECT v.id, v.product_id, COALESCE(v.sku, '')::text, p.title::text, COALESCE(v.title, '')::text, 'variation'::text
FROM commerce.product_variants v
JOIN commerce.products p ON p.id = v.product_id
WHERE v.status = 'publish' AND p.status = 'active' AND v.id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY 1;
