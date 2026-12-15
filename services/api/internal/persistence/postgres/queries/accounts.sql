-- name: CreateUser :one
INSERT INTO users (email, name, password_hash) VALUES ($1, $2, $3) RETURNING *;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE email = $1;

-- name: GetUser :one
SELECT * FROM users WHERE id = $1;

-- name: RecordFailedSignIn :exec
-- The caller holds the row lock and computes the progressive lock from the count.
UPDATE users SET failed_sign_ins = sqlc.arg(failures)::int, locked_until = sqlc.narg(locked_until)::timestamptz
WHERE id = sqlc.arg(id);

-- name: RecordSignIn :exec
UPDATE users SET failed_sign_ins = 0, locked_until = NULL WHERE id = $1;

-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3);

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = $1;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE user_id = $1 AND expires_at <= now();

-- name: ResolveSession :one
-- The signed-in user, instance identity and active owner membership.
-- With account mail configured, only verified users' sessions count.
SELECT i.store_id, u.id AS user_id, u.locale, m.role AS store_role
FROM sessions s CROSS JOIN public.store_identity i
JOIN users u ON u.id = s.user_id
LEFT JOIN memberships m ON m.user_id = u.id AND m.suspended_at IS NULL
WHERE s.token_hash = sqlc.arg(token_hash) AND s.expires_at > now()
  AND (u.email_verified_at IS NOT NULL OR NOT sqlc.arg(require_verified)::bool);

-- name: LockAccountSetup :exec
SELECT pg_advisory_xact_lock(1464819713);

-- name: CountUsers :one
SELECT count(*) FROM users;

-- name: SetUserLocale :one
-- A NULL locale follows the browser.
UPDATE users SET locale = sqlc.narg(locale) WHERE id = @id RETURNING *;

-- name: StoreMemberNames :many
-- Names of the given users who are owners or team members of the store (suspended included), for screens that
-- say who did something without the paid team roster.
SELECT u.id, u.name FROM users u
WHERE u.id = ANY(sqlc.arg(ids)::uuid[]) AND (
    EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = u.id)
    OR EXISTS (SELECT 1 FROM team_members t WHERE t.user_id = u.id));
