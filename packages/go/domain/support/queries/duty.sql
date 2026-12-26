-- name: GetDuty :one
SELECT paused,version FROM commerce.support_duty WHERE singleton;

-- name: LockDuty :one
SELECT paused FROM commerce.support_duty WHERE singleton FOR SHARE;

-- name: ChangeDuty :one
UPDATE commerce.support_duty SET paused=$1, version=version+1
WHERE singleton AND version=$2 RETURNING version;

-- name: DutyReceipt :one
SELECT paused,version FROM commerce.support_duty_receipts WHERE actor_id=$1 AND client_key=$2;

-- name: SaveDutyReceipt :execrows
INSERT INTO commerce.support_duty_receipts(actor_id,client_key,paused,version)
VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING;

-- name: WakeAfterResume :exec
UPDATE commerce.support_wake SET dirty=true, due_at=coalesce(due_at,now())
WHERE expires_at>now() AND EXISTS (
 SELECT FROM commerce.support_conversations c
 WHERE c.needs_reply AND c.mode='bot' AND c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz));

-- name: RecordSync :exec
-- Only a successful pending queue read by a reply-capable token is a duty signal.
INSERT INTO commerce.support_duty_tokens AS d(token_id,last_sync_at)
SELECT t.id,now() FROM public.integration_tokens t
WHERE t.id=$1 AND t.revoked_at IS NULL AND t.deleted_at IS NULL AND t.expires_at>now()
 AND ARRAY['support.read','support.reply'] <@ t.scopes
ON CONFLICT(token_id) DO UPDATE SET last_sync_at=excluded.last_sync_at,offline_at=NULL,expired_at=NULL
WHERE d.last_sync_at IS NULL OR d.last_sync_at<excluded.last_sync_at-interval '15 seconds';

-- name: BotAvailable :one
-- A subscription alone does not establish that an assistant is scanning the queue.
SELECT EXISTS (
 SELECT FROM commerce.support_duty_tokens d JOIN public.integration_tokens t ON t.id=d.token_id
 WHERE d.last_sync_at>now()-interval '15 minutes'
 AND t.revoked_at IS NULL AND t.deleted_at IS NULL AND t.expires_at>now()
 AND ARRAY['support.read','support.reply'] <@ t.scopes
 AND EXISTS (SELECT FROM commerce.support_duty WHERE singleton AND NOT paused)
);

-- name: DutyBots :many
SELECT t.id,t.name,t.expires_at,d.last_sync_at,
 (coalesce(d.last_sync_at,d.started_at)<=now()-interval '15 minutes')::boolean AS stale,
 (t.expires_at>now() AND t.expires_at<=now()+interval '10 minutes')::boolean AS expiring,
 (t.expires_at<=now())::boolean AS expired
FROM commerce.support_duty_tokens d JOIN public.integration_tokens t ON t.id=d.token_id
WHERE t.revoked_at IS NULL AND t.deleted_at IS NULL AND ARRAY['support.read','support.reply'] <@ t.scopes
ORDER BY t.expires_at,t.id;

-- name: WaitingSummary :one
SELECT count(*) AS waiting_count,count(*) FILTER (WHERE w.since<=now()-interval '15 minutes') AS overdue
FROM commerce.support_waiting w JOIN commerce.support_conversations c ON c.id=w.conversation_id
WHERE c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz);

-- name: WaitingList :many
SELECT w.conversation_id,w.since,c.mode
FROM commerce.support_waiting w JOIN commerce.support_conversations c ON c.id=w.conversation_id
WHERE c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz)
ORDER BY w.since,w.conversation_id LIMIT 50;
