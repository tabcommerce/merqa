-- name: InsertAuditEvent :exec
INSERT INTO audit_events (user_id, action, resource_type, resource_id, changes, outcome, error)
VALUES ( $1, $2, $3, $4, $5, $6, $7);

-- name: ListAuditEvents :many
-- Newest first; resource filters are optional ('' matches all).
SELECT e.id, e.action, e.resource_type, e.resource_id, e.changes, e.outcome, e.error, e.created_at,
       COALESCE(u.name, '')::text AS user_name, COALESCE(u.email, '')::text AS user_email
FROM audit_events e
LEFT JOIN users u ON u.id = e.user_id
WHERE (sqlc.arg(resource_type)::text = '' OR e.resource_type = sqlc.arg(resource_type))
  AND (sqlc.arg(resource_id)::text = '' OR e.resource_id = sqlc.arg(resource_id))
  AND (sqlc.narg(before_id)::bigint IS NULL OR e.id < sqlc.narg(before_id))
ORDER BY e.id DESC
LIMIT sqlc.arg(max_rows);
