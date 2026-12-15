-- Online Jobs, in the export snapshot. On each call pass 1..500 rows.
-- Cursor is exclusive; first_page bypasses the all-zero initial cursor.
-- name: ExportCustomerAccountsPage :many
SELECT source_id,customer_id,wishlist FROM customer_account_bindings
WHERE (sqlc.arg(first_page)::boolean OR
 (source_id,customer_id) > (sqlc.arg(after_source)::uuid,sqlc.arg(after_customer)::bigint))
ORDER BY source_id,customer_id LIMIT sqlc.arg(page_size)::int;

-- name: ExportCheckoutRecoveryPage :many
SELECT source_id,id,email,lines,state,version,created_at,mutated_at,expires_at
FROM commerce.recovery_generations WHERE (sqlc.arg(first_page)::boolean OR (source_id,id) > (sqlc.arg(after_source)::uuid,sqlc.arg(after_id)::uuid))
ORDER BY source_id,id LIMIT sqlc.arg(page_size)::int;
