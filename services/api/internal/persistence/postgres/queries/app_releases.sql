-- name: AppConnections :one
SELECT EXISTS(SELECT FROM klaviyo_settings) AS klaviyo,
       EXISTS(SELECT FROM klaviyo_settings WHERE enabled) AS klaviyo_enabled,
       EXISTS(SELECT FROM shipping_provider_connections WHERE provider='shippo') AS shippo;

-- name: AppReleaseCandidates :many
SELECT a.id FROM external_apps a
LEFT JOIN external_app_releases r ON r.app_id=a.id
WHERE a.state='installed' AND a.credential_state='active' AND NOT coalesce(r.paused,false)
AND EXISTS (SELECT FROM memberships WHERE role='owner' AND suspended_at IS NULL)
AND NOT EXISTS (SELECT FROM store_exit)
ORDER BY r.app_id IS NOT NULL, a.id;

-- name: AppReleaseSource :one
SELECT a.client_id,a.metadata,a.manifest_digest,a.revision,coalesce(r.generation,0)::bigint AS generation,
       coalesce(r.paused,false)::boolean AS paused
FROM external_apps a
JOIN integration_tokens t ON t.id=a.token_id
LEFT JOIN external_app_releases r ON r.app_id=a.id
WHERE a.id=$1 AND a.state='installed' AND a.credential_state='active' AND t.revoked_at IS NULL
AND EXISTS (SELECT FROM memberships WHERE role='owner' AND suspended_at IS NULL)
AND NOT EXISTS (SELECT FROM store_exit);

-- name: CachedAppRelease :one
SELECT * FROM external_app_releases WHERE app_id=$1;

-- name: SaveAppRelease :exec
INSERT INTO external_app_releases (app_id,manifest_digest,active,previous,high_water,paused)
VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT (app_id) DO UPDATE
SET active=EXCLUDED.active, previous=EXCLUDED.previous, high_water=EXCLUDED.high_water,
    paused=EXCLUDED.paused, manifest_digest=EXCLUDED.manifest_digest, generation=external_app_releases.generation+1;

-- name: RebindAppRelease :exec
UPDATE external_app_releases SET manifest_digest=$2, generation=generation+1 WHERE app_id=$1;

-- name: DeleteAppRelease :exec
DELETE FROM external_app_releases WHERE app_id=$1;

-- name: ReleaseReceipt :one
SELECT changes FROM audit_events WHERE resource_type='app_release_command'
AND resource_id=$1 ORDER BY id DESC LIMIT 1;
