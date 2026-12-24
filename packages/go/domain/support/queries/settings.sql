-- name: Settings :one
SELECT support_enabled, version FROM commerce.store_settings WHERE singleton;

-- name: CreateSettings :one
INSERT INTO commerce.store_settings (support_enabled) VALUES ($1)
ON CONFLICT (singleton) DO NOTHING RETURNING version;

-- name: ChangeSettings :one
UPDATE commerce.store_settings SET support_enabled = $1, version = version + 1, updated_at = now()
WHERE singleton AND version = $2 RETURNING version;

-- name: SettingsReceipt :one
SELECT enabled, expected_version, version FROM commerce.support_settings_receipts
WHERE actor_id = $1 AND client_key = $2;

-- name: RecordSettings :execrows
INSERT INTO commerce.support_settings_receipts (actor_id, client_key, expected_version, enabled, version)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (actor_id, client_key) DO NOTHING;
