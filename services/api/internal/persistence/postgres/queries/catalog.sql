-- name: RetainCatalogMarketAssignments :exec
WITH removed AS (
 DELETE FROM commerce.catalog_markets m WHERE NOT (m.market_id=ANY(coalesce(@keep::text[],ARRAY[]::text[])))
 RETURNING market_id
)
UPDATE commerce.catalog_settings SET version=gen_random_uuid() WHERE EXISTS (SELECT FROM removed);
