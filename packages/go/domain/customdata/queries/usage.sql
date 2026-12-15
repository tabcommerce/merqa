-- name: EnsureExtensionUsage :exec
INSERT INTO commerce.extension_usage(singleton) VALUES (true) ON CONFLICT DO NOTHING;

-- name: LockExtensionUsage :one
SELECT used_rows,used_bytes FROM commerce.extension_usage FOR UPDATE;

-- name: WriteExtensionUsage :exec
UPDATE commerce.extension_usage SET used_rows=$1,used_bytes=$2;
