-- name: GetThemeCreationReceipt :one
SELECT * FROM theme_creation_receipts WHERE operation_id=$1;

-- name: RecordThemeCreationReceipt :exec
INSERT INTO theme_creation_receipts(operation_id,request_hash,theme_id,revision_id)
VALUES($1,$2,$3,$4);
