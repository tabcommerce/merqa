-- name: CreateDeveloperAttempt :exec
INSERT INTO developer_attempts(device_hash,user_code_hash,device_name,scopes,expires_at,next_poll_at)
VALUES($1,$2,$3,$4,$5,$6);

-- name: LockDeveloperAttempt :one
SELECT * FROM developer_attempts WHERE device_hash=$1 FOR UPDATE;

-- name: LockDeveloperUserCode :one
SELECT * FROM developer_attempts WHERE user_code_hash=$1 FOR UPDATE;

-- name: DecideDeveloperAttempt :exec
UPDATE developer_attempts SET state=$2,user_id=$3 WHERE device_hash=$1;

-- name: PollDeveloperAttempt :exec
UPDATE developer_attempts SET next_poll_at=$2,interval_seconds=$3 WHERE device_hash=$1;

-- name: ConsumeDeveloperAttempt :exec
UPDATE developer_attempts SET state='consumed' WHERE device_hash=$1;

-- name: DeveloperOwner :one
SELECT EXISTS(SELECT 1 FROM memberships m WHERE m.user_id=sqlc.arg(user_id) AND m.suspended_at IS NULL) AS owner,
 EXISTS(SELECT 1 FROM store_exit e) AS exiting;

-- name: CreateDeveloperGrant :exec
INSERT INTO developer_grants(id,user_id,device_name,scopes,access_hash,refresh_hash,access_expires_at,expires_at,created_at,last_used_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$9);

-- name: GetDeveloperAccess :one
SELECT * FROM developer_grants WHERE access_hash=$1;

-- name: LockDeveloperRefresh :one
SELECT g.* FROM developer_grants g JOIN developer_refresh_history h ON h.grant_id=g.id WHERE h.token_hash=$1 FOR UPDATE OF g;

-- name: RevokeDeveloperGrant :exec
UPDATE developer_grants SET revoked=true WHERE id=$1;

-- name: RevokeOwnDeveloperGrant :execrows
UPDATE developer_grants SET revoked=true WHERE id=$1 AND user_id=$2;

-- name: RememberDeveloperRefresh :exec
INSERT INTO developer_refresh_history(token_hash,grant_id) VALUES($1,$2);

-- name: RotateDeveloperGrant :exec
UPDATE developer_grants SET access_hash=$2,refresh_hash=$3,access_expires_at=$4,last_used_at=$5 WHERE id=$1;

-- name: ListDeveloperGrants :many
SELECT id,(SELECT store_id FROM public.store_identity) AS store_id,device_name,scopes,created_at,last_used_at,expires_at,revoked FROM developer_grants WHERE user_id=$1 ORDER BY created_at DESC LIMIT 100;

-- name: LockDeveloperAttemptCapacity :exec
SELECT pg_advisory_xact_lock(1464819726);

-- name: CountActiveDeveloperAttempts :one
SELECT count(*) FROM developer_attempts WHERE expires_at>sqlc.arg(now)::timestamptz;

-- name: PruneExpiredDeveloperAttempts :exec
DELETE FROM developer_attempts WHERE device_hash IN (SELECT device_hash FROM developer_attempts WHERE expires_at<=sqlc.arg(now)::timestamptz ORDER BY expires_at LIMIT 100);
