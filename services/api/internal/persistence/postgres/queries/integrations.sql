-- Integrations (public-admin-api.md "Integrations"): an owner-created object with a name, explicit
-- scopes and one mq_api_ key, stored hashed. Its webhooks are application_installations rows
-- (applications.sql) and its request receipts integration_requests rows.

-- name: LockIntegrationStore :one
SELECT singleton FROM stores WHERE singleton FOR NO KEY UPDATE;

-- name: IntegrationOwner :one
SELECT EXISTS(SELECT 1 FROM memberships m WHERE m.user_id=sqlc.arg(user_id) AND m.role='owner' AND m.suspended_at IS NULL) AS owner,
 EXISTS(SELECT 1 FROM store_exit e) AS exiting;

-- name: CountActiveIntegrationTokens :one
SELECT count(*) FROM integration_tokens WHERE kind='owner' AND revoked_at IS NULL AND expires_at>sqlc.arg(now)::timestamptz;

-- name: CreateIntegrationToken :exec
INSERT INTO integration_tokens(id,user_id,name,scopes,token_hash,created_at,expires_at,quota_window)
VALUES($1,$2,$3,$4,$5,$6,$7,$6);

-- name: GetIntegrationToken :one
SELECT * FROM integration_tokens WHERE kind='owner' AND id=$1;

-- name: ListIntegrationTokens :many
SELECT * FROM integration_tokens WHERE kind='owner' AND deleted_at IS NULL ORDER BY (revoked_at IS NULL AND expires_at>now()) DESC,created_at DESC,id LIMIT 100;

-- name: FindIntegrationToken :one
SELECT * FROM integration_tokens WHERE token_hash=$1;

-- Name and scopes change at the expected revision; the key is untouched.
-- name: UpdateIntegrationToken :one
UPDATE integration_tokens SET name=sqlc.arg(name),scopes=sqlc.arg(scopes),revision=revision+1
WHERE kind='owner' AND id=sqlc.arg(id) AND revision=sqlc.arg(revision) AND revoked_at IS NULL AND deleted_at IS NULL RETURNING *;

-- Rotation replaces the key in place: the earlier secret stops being admitted with this statement, and
-- the integration keeps its identity, scopes, webhooks and receipts. An expired integration is renewed.
-- name: RotateIntegrationToken :one
UPDATE integration_tokens SET token_hash=sqlc.arg(token_hash),expires_at=sqlc.arg(expires_at),revision=revision+1
WHERE kind='owner' AND id=sqlc.arg(id) AND revision=sqlc.arg(revision) AND revoked_at IS NULL AND deleted_at IS NULL RETURNING *;

-- Idempotent: the first revocation sets the time and raises the revision.
-- name: RevokeIntegrationToken :execrows
UPDATE integration_tokens SET revision=revision+(revoked_at IS NULL)::int,revoked_at=COALESCE(revoked_at,sqlc.arg(now)::timestamptz) WHERE kind='owner' AND id=$1 AND deleted_at IS NULL;

-- name: IntegrationTokenInUse :one
SELECT EXISTS(SELECT 1 FROM application_installations WHERE token_id=$1 AND desired_state<>'removed') AS in_use;

-- name: DeleteIntegrationToken :execrows
UPDATE integration_tokens SET deleted_at=sqlc.arg(now)::timestamptz WHERE kind='owner' AND id=$1 AND deleted_at IS NULL;

-- Retention: integrations revoked, or deleted from the list, before the cutoff go with their receipts.
-- An expired integration that was neither stays: its owner can still rotate it.
-- name: PruneIntegrationTokens :exec
DELETE FROM integration_tokens WHERE kind='owner' AND (revoked_at<sqlc.arg(cutoff)::timestamptz OR deleted_at<sqlc.arg(cutoff)::timestamptz);

-- name: IntegrationConcurrency :one
SELECT count(*) AS store_count,count(*) FILTER(WHERE token_id=$1) AS token_count FROM integration_requests
WHERE finished_at IS NULL AND lease_until>sqlc.arg(now)::timestamptz;

-- name: GetIntegrationStoreQuota :one
SELECT quota_window,quota_used FROM integration_limits;

-- name: UseIntegrationStoreQuota :exec
INSERT INTO integration_limits(quota_window,quota_used) VALUES($1,1)
ON CONFLICT(singleton) DO UPDATE SET quota_window=EXCLUDED.quota_window,
quota_used=CASE WHEN integration_limits.quota_window=EXCLUDED.quota_window THEN integration_limits.quota_used+1 ELSE 1 END;

-- name: UseIntegrationTokenQuota :exec
UPDATE integration_tokens SET last_used_at=sqlc.arg(now)::timestamptz,quota_window=sqlc.arg(quota_at)::timestamptz,
quota_used=CASE WHEN quota_window=sqlc.arg(quota_at)::timestamptz THEN quota_used+1 ELSE 1 END WHERE id=$1;

-- name: CreateIntegrationRequest :exec
INSERT INTO integration_requests(id,token_id,operation,started_at,lease_until) VALUES($1,$2,$3,$4,$5);

-- name: FinishIntegrationRequest :exec
UPDATE integration_requests SET finished_at=sqlc.arg(now)::timestamptz,status=sqlc.arg(status) WHERE id=sqlc.arg(id) AND finished_at IS NULL;

-- name: PruneIntegrationRequests :exec
DELETE FROM integration_requests r WHERE r.id IN (
 SELECT i.id FROM integration_requests i  ORDER BY i.started_at DESC,i.id OFFSET 1000
) AND (r.finished_at IS NOT NULL OR r.lease_until<=sqlc.arg(now)::timestamptz);

-- name: ListIntegrationRequests :many
SELECT r.*,t.name AS token_name FROM integration_requests r JOIN integration_tokens t ON t.id=r.token_id WHERE t.kind='owner'
 ORDER BY r.started_at DESC,r.id LIMIT 100;
