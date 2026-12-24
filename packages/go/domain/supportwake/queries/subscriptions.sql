-- name: ActiveTarget :one
SELECT target, (verified_at > now() - interval '5 minutes')::boolean AS verified
FROM commerce.support_wake WHERE id = $1 AND token_id = $2 AND expires_at > now();

-- name: Subscribe :one
WITH grant_row AS (
    SELECT t.id,t.expires_at FROM public.integration_tokens t
    WHERE t.id=sqlc.arg(token_id) AND t.revision=sqlc.arg(revision) AND revoked_at IS NULL AND deleted_at IS NULL
      AND t.expires_at > now() AND 'support.read' = ANY(scopes)
    FOR SHARE
)
INSERT INTO commerce.support_wake AS w (id, token_id, kind, target, expires_at)
SELECT sqlc.arg(id)::uuid, t.id, sqlc.arg(kind)::text, sqlc.arg(target)::bytea, least(t.expires_at, sqlc.arg(expiry)::timestamptz)
FROM grant_row t
ON CONFLICT (token_id,kind) DO UPDATE SET
    id = excluded.id, target = excluded.target, expires_at = excluded.expires_at,
    verified_at = CASE WHEN sqlc.arg(cached)::boolean AND w.id = excluded.id THEN w.verified_at ELSE now() END,
    dirty = CASE WHEN w.target = sqlc.arg(previous)::bytea AND w.expires_at > now() THEN w.dirty ELSE true END,
    due_at = CASE WHEN w.target = sqlc.arg(previous)::bytea AND w.expires_at > now() THEN w.due_at ELSE now() END,
    lease = CASE WHEN w.target = sqlc.arg(previous)::bytea AND w.expires_at > now() THEN w.lease END,
    event_id = CASE WHEN w.target = sqlc.arg(previous)::bytea AND w.expires_at > now() THEN w.event_id END,
    event_at = CASE WHEN w.target = sqlc.arg(previous)::bytea AND w.expires_at > now() THEN w.event_at END,
    attempts = CASE WHEN w.target = sqlc.arg(previous)::bytea AND w.expires_at > now() THEN w.attempts ELSE 0 END
RETURNING w.expires_at;

-- name: Unsubscribe :exec
DELETE FROM commerce.support_wake WHERE token_id = $1 AND id = $2;
