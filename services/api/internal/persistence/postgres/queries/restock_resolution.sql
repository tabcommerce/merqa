-- name: AdminValidRestockSources :one
-- Called with the order lock before posting stock or recording a write-off.
SELECT commerce.valid_restock_sources(sqlc.arg(order_id)::bigint)::boolean AS valid;
