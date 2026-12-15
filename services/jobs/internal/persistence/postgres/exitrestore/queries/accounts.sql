-- Offline exitrestore only; use a single transaction for the bundle. Its decoder
-- rejects extra/missing/duplicate JSON keys and invalid field shapes before SQL.
-- Compare affected rows with the decoded batch length. A tenant mismatch, duplicate
-- primary key or any other error aborts the entire restore; do not upsert or skip.
-- name: RestoreCustomerAccountsBatch :execrows
INSERT INTO customer_account_bindings(source_id,customer_id,wishlist)
SELECT  r.source_id,r.customer_id,r.wishlist
FROM jsonb_to_recordset(sqlc.arg(batch)::jsonb) AS r(source_id uuid,customer_id bigint,wishlist bigint[]);

-- name: RestoreCheckoutRecoveryBatch :execrows
INSERT INTO commerce.recovery_generations(source_id,id,email,lines,state,version,created_at,mutated_at,expires_at)
SELECT r.source_id,r.id,r.email,r.lines,r.state,r.version,r.created_at,r.mutated_at,r.expires_at
FROM jsonb_to_recordset(sqlc.arg(batch)::jsonb) AS r(source_id uuid,id uuid,email text,lines jsonb,state text,version bigint,created_at timestamptz,mutated_at timestamptz,expires_at timestamptz);
