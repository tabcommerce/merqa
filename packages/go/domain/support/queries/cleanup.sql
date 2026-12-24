-- name: PruneMessages :exec
DELETE FROM commerce.support_messages WHERE (conversation_id,seq) IN (
 SELECT conversation_id,seq FROM commerce.support_messages
 WHERE created_at<=now()-interval '90 days' ORDER BY created_at LIMIT 2000);

-- name: PruneConversations :exec
DELETE FROM commerce.support_conversations c
WHERE c.id IN (SELECT id FROM commerce.support_conversations WHERE last_at<=now()-interval '90 days'
 ORDER BY last_at LIMIT 500)
AND c.last_at<=now()-interval '90 days'
AND NOT EXISTS (SELECT FROM commerce.support_messages WHERE conversation_id=c.id);

-- name: ClaimFiles :many
UPDATE commerce.support_files SET retry_at=now()+interval '10 minutes'
WHERE id IN (SELECT id FROM commerce.support_files WHERE greatest(expires_at,retry_at)<=now()
 ORDER BY greatest(expires_at,retry_at) LIMIT 32 FOR UPDATE SKIP LOCKED) RETURNING id;

-- name: ForgetFiles :exec
DELETE FROM commerce.support_files WHERE id=ANY($1::uuid[]) AND expires_at<=now();
