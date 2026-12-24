-- name: Inbox :many
SELECT c.* FROM commerce.support_conversations c
WHERE (c.last_at,c.id)<(sqlc.arg(before_at)::timestamptz,sqlc.arg(before_id)::uuid)
AND c.last_at>now()-interval '90 days'
AND (sqlc.arg(term)::text='' OR EXISTS (
 SELECT FROM commerce.support_messages m WHERE m.conversation_id=c.id
 AND m.created_at>now()-interval '90 days' AND strpos(lower(m.body),lower(sqlc.arg(term)))>0))
ORDER BY c.last_at DESC,c.id DESC LIMIT sqlc.arg(page_size);

-- name: SetEnabled :exec
INSERT INTO commerce.store_settings AS s (support_enabled) VALUES ($1)
ON CONFLICT (singleton) DO UPDATE SET support_enabled=excluded.support_enabled,
 version=s.version+1, updated_at=now() WHERE s.support_enabled<>excluded.support_enabled;

-- name: Pending :many
-- Keep the partial index usable even after PostgreSQL switches to generic plans.
SELECT c.* FROM commerce.support_conversations c
WHERE (c.last_at,c.id)<(sqlc.arg(before_at)::timestamptz,sqlc.arg(before_id)::uuid)
AND c.last_at>now()-interval '90 days' AND c.needs_reply AND c.mode='bot'
ORDER BY c.last_at DESC,c.id DESC LIMIT sqlc.arg(page_size);
