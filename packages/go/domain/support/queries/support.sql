-- name: Identity :one
SELECT store_id FROM public.store_identity;

-- name: LockConversation :one
SELECT * FROM commerce.support_conversations WHERE id=$1 AND last_at>now()-interval '90 days' FOR UPDATE;

-- name: Conversation :one
SELECT * FROM commerce.support_conversations WHERE id=$1 AND last_at>now()-interval '90 days';

-- name: Previous :one
SELECT seq,digest FROM commerce.support_messages
WHERE conversation_id=$1 AND actor_kind=$2 AND actor_id=$3 AND client_key=$4;

-- name: AppendMessage :exec
INSERT INTO commerce.support_messages(conversation_id,seq,actor_kind,actor_id,action,body,file_id,client_key,digest,created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10);

-- name: Advance :one
UPDATE commerce.support_conversations SET version=version+1,mode=$2,needs_reply=$3,resolved=$4,
last_at=greatest(clock_timestamp(),last_at+interval '1 microsecond')
WHERE id=$1 RETURNING *;

-- name: History :many
SELECT m.seq,m.actor_kind,m.action,m.body,m.created_at,f.id AS file_id,f.mime,f.size_bytes
FROM commerce.support_messages m LEFT JOIN commerce.support_files f ON f.id=m.file_id AND f.expires_at>now()
WHERE m.conversation_id=$1 AND m.seq>$2 AND m.seq<=sqlc.arg(through)
AND m.created_at>now()-interval '90 days' AND (NOT sqlc.arg(guest)::boolean OR m.action IN ('message','reply'))
ORDER BY m.seq LIMIT 51;

-- name: Reserve :exec
INSERT INTO commerce.support_files(id,mime,size_bytes,sha256) VALUES ($1,$2,$3,$4);

-- name: Attach :execrows
UPDATE commerce.support_files SET expires_at=now()+interval '30 days' WHERE id=$1 AND expires_at>now();

-- name: Download :one
SELECT f.mime,f.sha256 FROM commerce.support_files f JOIN commerce.support_messages m ON m.file_id=f.id
WHERE m.conversation_id=$1 AND f.id=$2 AND f.expires_at>now() AND m.created_at>now()-interval '90 days';

-- name: Enabled :one
SELECT EXISTS (SELECT FROM commerce.store_settings WHERE support_enabled OR support_installation_id IS NOT NULL);
