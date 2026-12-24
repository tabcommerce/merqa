-- name: Settings :one
SELECT (support_enabled OR support_installation_id IS NOT NULL)::boolean AS enabled, version,
 coalesce(support_installation_id::text,'')::text AS installation_id FROM commerce.store_settings WHERE singleton;

-- name: LockSupportInstallation :one
SELECT id FROM public.external_apps WHERE id=$1 AND state='installed' AND credential_state='active'
 AND ARRAY['support.read','support.reply'] <@ scopes FOR SHARE;

-- name: CreateSettings :one
INSERT INTO commerce.store_settings (support_enabled,support_installation_id) VALUES ($1,nullif(sqlc.arg(link)::text,'')::uuid)
ON CONFLICT (singleton) DO NOTHING RETURNING version;

-- name: ChangeSettings :one
UPDATE commerce.store_settings SET support_enabled = $1, support_installation_id=nullif(sqlc.arg(link)::text,'')::uuid,
 version = version + 1, updated_at = now()
WHERE singleton AND version = $2 RETURNING version;

-- name: SettingsReceipt :one
SELECT enabled, expected_version, version,coalesce(installation_id::text,'')::text AS link FROM commerce.support_settings_receipts
WHERE actor_id = $1 AND client_key = $2;

-- name: RecordSettings :execrows
INSERT INTO commerce.support_settings_receipts (actor_id, client_key, expected_version, enabled, version,installation_id)
VALUES ($1, $2, $3, $4, $5,nullif(sqlc.arg(link)::text,'')::uuid)
ON CONFLICT (actor_id, client_key) DO NOTHING;
