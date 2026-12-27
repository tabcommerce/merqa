-- name: EnsureNativeCatalogSettings :exec
-- A store's catalog settings exist from its first catalog read or write: no catalogs, at a first version.
INSERT INTO commerce.catalog_settings (singleton) VALUES (true)
ON CONFLICT (singleton) DO NOTHING;

-- name: LockNativeCatalogSettings :one
-- First read of every catalog write transaction (READ COMMITTED): the settings row is the lock that
-- serializes partial price patches, catalog removal and a market save's reconciliation.
SELECT s.version FROM commerce.catalog_settings s FOR NO KEY UPDATE;

-- name: GetNativeCatalogSettings :one
-- Read after acquiring the lock, with a fresh READ COMMITTED snapshot.
SELECT s.version,commerce.catalog_document()::jsonb AS catalogs FROM commerce.catalog_settings s;

-- name: ReplaceNativeCatalogSettings :one
WITH prior AS MATERIALIZED (
 SELECT s.version,commerce.catalog_document()::jsonb AS catalogs FROM commerce.catalog_settings s
 WHERE s.version= @expected_version
), saved AS (
 UPDATE commerce.catalog_settings s SET version=gen_random_uuid()
 FROM prior WHERE s.version=prior.version AND prior.catalogs<> @catalogs::jsonb
 RETURNING s.version,commerce.replace_catalogs(@catalogs::jsonb)
)
SELECT version FROM saved UNION ALL SELECT version FROM prior WHERE catalogs= @catalogs::jsonb;

-- name: GetNativeCatalogPrices :many
SELECT coalesce(i.variant_id,i.product_id)::bigint AS concrete_id,i.id AS sale_item_id,
 coalesce(p.price_version::text,'absent')::text AS price_version,p.price,p.compare_at_price,
 coalesce(p.quantity_prices,'[]')::jsonb AS quantity_prices
FROM commerce.sale_items i LEFT JOIN commerce.catalog_price_values p ON i.id=p.sale_item_id AND p.catalog_id= @catalog_id::text
WHERE coalesce(i.variant_id,i.product_id) = ANY(@ids::bigint[]) ORDER BY 1;

-- name: GetCatalogPriceReceipt :one
SELECT intent, response FROM commerce.catalog_price_receipts WHERE request_key= @request_key;

-- name: RecordCatalogPriceReceipt :exec
INSERT INTO commerce.catalog_price_receipts(request_key,intent,response) VALUES(@request_key,@intent,@response);

-- name: PatchNativeCatalogPrices :exec
-- The settings lock serializes the version checks, including the absence of a row.
WITH written AS (
 INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor,compare_at_minor)
 SELECT c.catalog_id,(item->>'sale_item_id')::uuid,
   commerce.catalog_minor(item->>'price',c.currency_decimals),
   commerce.catalog_minor(item->>'compare_at_price',c.currency_decimals)
 FROM commerce.catalogs c CROSS JOIN jsonb_array_elements(@prices::jsonb) item
 WHERE c.catalog_id= @catalog_id::text
 ON CONFLICT (catalog_id,sale_item_id) DO UPDATE SET
 price_minor=excluded.price_minor,compare_at_minor=excluded.compare_at_minor,price_version=gen_random_uuid()
 RETURNING catalog_id,sale_item_id
)
DELETE FROM commerce.catalog_price_tiers t USING written w
 WHERE t.catalog_id=w.catalog_id AND t.sale_item_id=w.sale_item_id;

-- name: InsertNativeCatalogTiers :exec
INSERT INTO commerce.catalog_price_tiers(catalog_id,sale_item_id,minimum_quantity,price_minor)
 SELECT c.catalog_id,(item->>'sale_item_id')::uuid,(tier->>'minimum_quantity')::int,
        commerce.catalog_minor(tier->>'price',c.currency_decimals)
 FROM commerce.catalogs c CROSS JOIN jsonb_array_elements(@prices::jsonb) item
 CROSS JOIN LATERAL jsonb_array_elements(item->'quantity_prices') tier
 WHERE c.catalog_id= @catalog_id::text;

-- name: NativeCatalogEditorItems :many
-- Lock parent products in ascending order before their variants. A catalog
-- patch cannot outlive an unpublish, deletion or change of product kind.
WITH targets AS MATERIALIZED (
    SELECT i.id, i.product_id, i.variant_id FROM commerce.sale_items i
    WHERE i.id=ANY(@ids::uuid[])
), parents AS MATERIALIZED (
    SELECT p.id,p.sku,p.title FROM commerce.products p
    WHERE p.status='active' AND p.id IN (SELECT t.product_id FROM targets t)
    ORDER BY p.id FOR SHARE OF p
), variants AS MATERIALIZED (
    SELECT v.id,v.product_id,v.sku,v.title FROM commerce.product_variants v
    JOIN parents p ON p.id=v.product_id
    WHERE v.status='publish' AND v.id IN (SELECT t.variant_id FROM targets t)
    ORDER BY v.id FOR SHARE OF v
)
SELECT t.id AS sale_item_id, coalesce(t.variant_id,t.product_id)::bigint AS entity_id,
       t.product_id AS parent_id,
       coalesce(CASE WHEN t.variant_id IS NULL THEN p.sku ELSE v.sku END,'')::text AS sku,
       p.title::text AS product, coalesce(v.title,'')::text AS variant,
       CASE WHEN t.variant_id IS NULL THEN 'simple' ELSE 'variation' END::text AS kind
FROM targets t JOIN parents p ON p.id=t.product_id
LEFT JOIN variants v ON v.id=t.variant_id AND v.product_id=t.product_id
WHERE t.variant_id IS NULL OR v.id IS NOT NULL
ORDER BY 2;

-- name: NativeCatalogExport :many
WITH rows AS (
SELECT i.product_id,coalesce(i.variant_id,0)::bigint AS variant_id,
 coalesce(CASE WHEN i.variant_id IS NULL THEN p.sku ELSE v.sku END,'')::text AS sku,
 p.title::text AS product,coalesce(v.title,'')::text AS variant,
 ((EXISTS(SELECT FROM commerce.catalog_products m WHERE m.catalog_id=c.catalog_id AND m.product_id=i.product_id)
 = (coalesce(c.properties->>'selection','all')='selected')) AND NOT EXISTS (
 SELECT FROM commerce.catalog_exclusions x WHERE x.catalog_id=c.catalog_id AND x.sale_item_id=i.id))::boolean AS included,
 a.price,a.compare_at_price,coalesce(a.quantity_prices,'[]')::jsonb AS quantity_prices
FROM commerce.catalogs c CROSS JOIN commerce.sale_items i
JOIN commerce.products p ON p.id=i.product_id
LEFT JOIN commerce.product_variants v ON v.id=i.variant_id
LEFT JOIN commerce.catalog_price_values a ON a.catalog_id=c.catalog_id AND a.sale_item_id=i.id
WHERE c.catalog_id= @catalog_id::text AND p.status='active' AND (i.variant_id IS NULL OR v.status='publish')
 AND (@scope::text<>'priced' OR a.price IS NOT NULL OR a.compare_at_price IS NOT NULL OR a.quantity_prices<>'[]')
)
SELECT * FROM rows WHERE @scope::text<>'included' OR included ORDER BY product_id,variant_id LIMIT 5001;

-- name: NativeCatalogFileItems :many
-- Resolve spreadsheet identifiers in one read snapshot. Two matches suffice
-- to reject an ambiguous SKU even in a store with many duplicate values.
WITH candidates AS (
 SELECT i.id AS sale_item_id,coalesce(i.variant_id,i.product_id)::bigint AS entity_id,
        i.product_id AS parent_id,
        coalesce(CASE WHEN i.variant_id IS NULL THEN p.sku ELSE v.sku END,'')::text AS sku,
        p.title::text AS product,coalesce(v.title,'')::text AS variant,
        CASE WHEN i.variant_id IS NULL THEN 'simple' ELSE 'variation' END::text AS kind
 FROM commerce.sale_items i JOIN commerce.products p ON p.id=i.product_id
 LEFT JOIN commerce.product_variants v ON v.id=i.variant_id AND v.product_id=i.product_id
 WHERE p.status='active' AND (i.variant_id IS NULL OR v.status='publish')
), matches AS (
 SELECT c.*,row_number() OVER (PARTITION BY lower(btrim(c.sku)) ORDER BY c.entity_id) AS occurrence
 FROM candidates c WHERE c.entity_id=ANY(@ids::bigint[]) OR lower(btrim(c.sku))=ANY(@skus::text[])
)
SELECT sale_item_id,entity_id,parent_id,sku,product,variant,kind
FROM matches WHERE entity_id=ANY(@ids::bigint[]) OR occurrence<=2;
