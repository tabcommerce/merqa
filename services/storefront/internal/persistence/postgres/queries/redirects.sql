-- name: RedirectCandidate :one
-- Internal routing input, not a public response. Resolve canonical occupancy
-- first, and automatic identities only via the current visible catalog.
SELECT kind,resource_id,target FROM commerce.storefront_redirects
WHERE source_path=$1
ORDER BY id LIMIT 1;
