-- name: ExternalAppByClient :one
SELECT * FROM external_apps WHERE client_id=$1;

-- name: LockExternalAppByClient :one
SELECT * FROM external_apps WHERE client_id=$1 FOR UPDATE;

-- name: LockExternalAppCode :one
SELECT * FROM external_app_codes WHERE code_hash=$1 FOR UPDATE;

-- name: CreateExternalAppCode :exec
INSERT INTO external_app_codes(code_hash,client_id,redirect_uri,code_challenge,scopes,
    consented_by,metadata,manifest_digest,verified,expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10);

-- name: RedeemExternalAppCode :execrows
UPDATE external_app_codes SET redeemed_at= @stamp::timestamptz, installation_id= @installation::uuid
WHERE code_hash= @code_hash AND redeemed_at IS NULL AND expires_at> @stamp;

-- name: DeleteExpiredExternalAppCodes :exec
DELETE FROM external_app_codes WHERE expires_at<=$1;

-- name: CountExternalAppCodes :one
SELECT count(*) FROM external_app_codes;

-- name: CreateExternalAppToken :exec
INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
VALUES ('app',$1,$2,$3,$4,$5,$6,$5);

-- name: CreateExternalApp :one
INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,
    token_id,family_hash,refresh_hash,installer_id,verified,installed_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
RETURNING *;

-- name: LockExternalAppByFamily :one
SELECT * FROM external_apps WHERE family_hash=$1 FOR UPDATE;

-- name: RevokeExternalAppCredentials :execrows
WITH revoked AS (
    UPDATE external_apps SET credential_state='reauthorization_required', family_hash=NULL,
        refresh_hash=NULL, previous_refresh_hash=NULL, confirmed=false, rotated_at=NULL, revision=revision+1
    WHERE external_apps.id=$1 AND state='installed' AND credential_state='active' RETURNING token_id
)
UPDATE integration_tokens SET revoked_at=$2,revision=revision+1 WHERE id IN (SELECT token_id FROM revoked);

-- name: ExternalAppCapacity :one
SELECT count(*) FILTER (WHERE state='installed') AS installed,
       count(*) FILTER (WHERE metafield_namespace=sqlc.arg(namespace)::text AND client_id<>sqlc.arg(client_id)) AS conflicts
FROM external_apps;

-- name: LockExternalAppOwner :one
SELECT user_id FROM memberships WHERE user_id=$1 AND role='owner' AND suspended_at IS NULL FOR SHARE;

-- name: ExternalAppClock :one
SELECT clock_timestamp()::timestamptz AS stamp;

-- name: ExternalAppStoreActive :one
SELECT EXISTS(SELECT FROM memberships WHERE role='owner' AND suspended_at IS NULL)
 AND NOT EXISTS(SELECT FROM store_exit) AS active;

-- Keep spent slots until expiry but detach superseded grants from replay
-- detection. Only the code for the current family can revoke it.
-- name: RetireExternalAppGrants :exec
UPDATE external_app_codes SET code_hash=sha256(code_hash) WHERE installation_id=$1;

-- name: RemoveRetainedInstallation :execrows
WITH old AS (
    DELETE FROM external_apps WHERE external_apps.id=$1 AND state='uninstalled' RETURNING token_id
)
DELETE FROM integration_tokens WHERE id IN (SELECT token_id FROM old) AND kind='app' AND revoked_at IS NOT NULL;

-- name: ReauthorizeExternalApp :one
UPDATE external_apps SET name=$2,metadata=$3,manifest_digest=$4,scopes=$5,
    installer_id=$6,verified=$7,credential_state='active',family_hash=$8,refresh_hash=$9,
    previous_refresh_hash=NULL,confirmed=false,rotated_at=NULL,revision=revision+1
WHERE id=$1 AND state='installed' RETURNING *;

-- name: ReplaceExternalAppAccess :execrows
UPDATE integration_tokens SET token_hash=$2,expires_at=$3,name=$4,scopes=$5,revoked_at=NULL,revision=revision+1
WHERE kind='app' AND id=$1 AND deleted_at IS NULL;

-- name: RotateExternalAppRefresh :exec
UPDATE external_apps SET previous_refresh_hash=$2,refresh_hash=$3,rotated_at=$4,confirmed=false
WHERE id=$1;

-- name: ExternalAppAdmission :one
SELECT id,client_id,scopes,confirmed FROM external_apps
WHERE token_id=$1 AND state='installed' AND credential_state='active'
 AND EXISTS(SELECT FROM memberships WHERE role='owner' AND suspended_at IS NULL)
 AND NOT EXISTS(SELECT FROM store_exit);

-- name: ConfirmExternalAppAccess :exec
UPDATE external_apps SET confirmed=true WHERE id=$1 AND NOT confirmed;

-- name: LockExternalAppByID :one
SELECT * FROM external_apps WHERE id=$1 FOR UPDATE;

-- name: UninstallExternalApp :one
UPDATE external_apps SET state='uninstalled',credential_state='active',family_hash=NULL,refresh_hash=NULL,
 previous_refresh_hash=NULL,confirmed=false,rotated_at=NULL,uninstalled_at=$2,purge_at=$3,revision=revision+1
WHERE id=$1 AND state='installed' RETURNING *;

-- name: RevokeUninstalledAccess :exec
UPDATE integration_tokens SET revoked_at=coalesce(revoked_at,$2),revision=revision+1 WHERE id=$1 AND kind='app';

-- name: DeleteUnredeemedAppCodes :exec
DELETE FROM external_app_codes WHERE client_id=$1 AND redeemed_at IS NULL;

-- Read each installation and its visible subscriptions in one snapshot. Do
-- not project any hashes or sealed configuration into the admin read model.
-- name: AdminExternalApps :many
SELECT a.id,a.client_id,a.name,a.metadata,a.scopes,a.metafield_namespace,a.state,
       a.credential_state,a.installed_at,a.uninstalled_at,a.purge_at,a.revision,a.token_id,
       k.last_used_at,k.revoked_at,coalesce(nullif(btrim(u.name),''),u.email,'')::text AS installer,
       coalesce(a.purge_at < now()-interval '24 hours',false)::boolean AS purge_delayed,
       CASE WHEN a.credential_state='reauthorization_required' THEN
         coalesce((SELECT changes->>'reason' FROM audit_events
                   WHERE resource_type='external_app' AND resource_id=a.id::text
                     AND action='external_app.credentials_revoked' ORDER BY id DESC LIMIT 1),'')
         ELSE '' END::text AS revocation_reason,
       h.id AS webhook_id,h.name AS webhook_name,h.topics,h.desired_state,
       (h.config IS NOT NULL)::boolean AS configured,
       coalesce(recent.state,'')::text AS delivery_state,recent.finished_at AS last_delivery_at
FROM external_apps a
JOIN integration_tokens k ON k.id=a.token_id
LEFT JOIN memberships m ON m.user_id=a.installer_id
LEFT JOIN users u ON u.id=m.user_id
LEFT JOIN application_installations h ON a.state='installed' AND h.token_id=k.id AND h.desired_state<>'removed'
LEFT JOIN LATERAL (
    SELECT d.state,d.finished_at FROM app_event_deliveries d
    WHERE d.application_id=h.id AND d.finished_at IS NOT NULL
    ORDER BY d.finished_at DESC,d.id DESC LIMIT 1
) recent ON true
WHERE (sqlc.narg(installation)::uuid IS NULL OR a.id=sqlc.narg(installation))
  AND (sqlc.arg(include_purging)::boolean OR a.purge_at IS NULL OR a.purge_at>now() OR a.purge_at<now()-interval '24 hours')
ORDER BY (a.state='installed') DESC,lower(a.name),a.id,h.created_at DESC,h.id DESC;

-- name: AppRequestVolume :one
SELECT count(*) FILTER(WHERE token_id=$1 AND started_at>=now()-interval '24 hours') AS last_day,
       count(*) FILTER(WHERE token_id=$1 AND started_at>=now()-interval '7 days') AS last_week,
       coalesce(count(*)>=1000 AND min(started_at)>=now()-interval '7 days',false)::boolean AS truncated
FROM integration_requests;

-- name: ReduceExternalAppScopes :exec
WITH updated AS (
    UPDATE external_apps a SET scopes=$2,revision=revision+1 WHERE a.id=$1 RETURNING token_id
)
UPDATE integration_tokens SET scopes=$2,revision=revision+1
WHERE id IN (SELECT token_id FROM updated) AND kind='app';

-- name: ReattachAppFields :exec
UPDATE commerce.native_field_definitions SET external_app_id= @replacement::uuid WHERE external_app_id= @previous::uuid;

-- name: PurgeAppFields :one
SELECT commerce.purge_app_fields()::integer AS progress;

-- name: AcceptExternalAppDirectory :one
INSERT INTO external_app_directory (sequence)
SELECT sqlc.arg(candidate)::bigint
WHERE clock_timestamp() < sqlc.arg(expiry)::timestamptz
ON CONFLICT (singleton) DO UPDATE
SET sequence = EXCLUDED.sequence, accepted_at = clock_timestamp()
WHERE external_app_directory.sequence <= EXCLUDED.sequence
  AND clock_timestamp() < sqlc.arg(expiry)::timestamptz
RETURNING accepted_at;
