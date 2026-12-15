-- name: RevokeStoreDevelopment :exec
WITH grants AS (UPDATE developer_grants SET revoked=true),
 attempts AS (UPDATE developer_attempts SET state='denied' WHERE state IN ('pending','approved')),
 uploads AS (UPDATE theme_uploads SET state='aborted',updated_at=now() WHERE state IN ('prepared','transferring'))
DELETE FROM preview_sessions;
