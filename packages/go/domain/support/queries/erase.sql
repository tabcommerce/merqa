-- name: EnsureVisitor :exec
-- Do not reuse the ID, control mode or old receipts of an expired guest.
WITH expired AS (
 DELETE FROM commerce.support_conversations
 WHERE visitor_hash=$1 AND last_at<=(SELECT commerce.support_cutoff(now())::timestamptz) RETURNING id
)
INSERT INTO commerce.support_conversations(visitor_hash)
SELECT $1 FROM (SELECT count(*) FROM expired) AS barrier ON CONFLICT (visitor_hash) DO NOTHING;

-- name: LockVisitor :one
SELECT * FROM commerce.support_conversations WHERE visitor_hash=$1 FOR UPDATE;

-- name: Visitor :one
SELECT * FROM commerce.support_conversations WHERE visitor_hash=$1 AND last_at>(SELECT commerce.support_cutoff(now())::timestamptz);

-- name: Erase :exec
WITH erased AS (
 DELETE FROM commerce.support_conversations WHERE visitor_hash=$1 RETURNING id
)
UPDATE commerce.support_files SET expires_at=now() WHERE id IN
 (SELECT file_id FROM commerce.support_messages JOIN erased ON erased.id=conversation_id);

-- name: AddOrigin :exec
INSERT INTO commerce.support_origins(conversation_id,seq,product_id,variant_id,market,language)
VALUES ($1,$2,$3,$4,$5,$6);
