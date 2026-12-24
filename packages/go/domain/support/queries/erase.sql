-- name: EnsureVisitor :exec
INSERT INTO commerce.support_conversations(visitor_hash) VALUES ($1) ON CONFLICT (visitor_hash) DO NOTHING;

-- name: LockVisitor :one
SELECT * FROM commerce.support_conversations WHERE visitor_hash=$1 FOR UPDATE;

-- name: Visitor :one
SELECT * FROM commerce.support_conversations WHERE visitor_hash=$1 AND last_at>now()-interval '90 days';

-- name: Erase :exec
WITH erased AS (
 DELETE FROM commerce.support_conversations WHERE visitor_hash=$1 RETURNING id
)
UPDATE commerce.support_files SET expires_at=now() WHERE id IN
 (SELECT file_id FROM commerce.support_messages JOIN erased ON erased.id=conversation_id);
