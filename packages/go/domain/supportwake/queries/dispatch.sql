-- name: Prune :exec
DELETE FROM commerce.support_wake w
WHERE w.expires_at <= now() OR NOT EXISTS (
    SELECT FROM public.integration_tokens t WHERE t.id = w.token_id AND t.revoked_at IS NULL
      AND t.deleted_at IS NULL AND t.expires_at > now() AND 'support.read' = ANY(t.scopes)
);

-- name: Claim :one
WITH candidate AS (
    SELECT id FROM commerce.support_wake
    WHERE due_at <= now() ORDER BY due_at, id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE commerce.support_wake w
SET due_at = now() + interval '30 seconds', lease = sqlc.arg(lease_id)::uuid,
    dirty = CASE WHEN event_id IS NULL THEN false ELSE dirty END, attempts = attempts + 1,
    event_id = coalesce(event_id, gen_random_uuid()),
    event_at = CASE WHEN event_id IS NULL THEN now() ELSE event_at END
FROM candidate c WHERE w.id = c.id
RETURNING w.id, w.token_id, w.kind, w.target, w.event_id, w.event_at, w.attempts;

-- name: Ready :one
SELECT EXISTS (
    SELECT FROM commerce.support_wake w JOIN public.integration_tokens t ON w.token_id=t.id
    WHERE w.id = sqlc.arg(id) AND w.lease = sqlc.arg(lease_id)::uuid AND w.expires_at > now()
      AND t.revoked_at IS NULL AND t.deleted_at IS NULL AND t.expires_at > now()
      AND 'support.read' = ANY(t.scopes)
) AND EXISTS (
    SELECT FROM commerce.support_conversations WHERE mode = 'bot' AND needs_reply AND last_at > (SELECT commerce.support_cutoff(now())::timestamptz)
    AND NOT EXISTS(SELECT FROM commerce.support_duty WHERE paused)
) AS ready;

-- name: DropReceiver :exec
DELETE FROM commerce.support_wake WHERE id = $1 AND lease = sqlc.arg(lease_id)::uuid;

-- name: Complete :exec
UPDATE commerce.support_wake SET lease = NULL, attempts = 0, event_id = NULL,
    event_at = CASE WHEN sqlc.arg(sent)::boolean THEN event_at END,
    due_at = CASE WHEN dirty THEN now() + CASE WHEN kind = 'grok' THEN interval '20 seconds' ELSE interval '1 second' END END
WHERE id = sqlc.arg(id) AND lease = sqlc.arg(lease_id)::uuid;

-- name: Retry :exec
UPDATE commerce.support_wake SET lease = NULL,
    due_at = now() + make_interval(secs => sqlc.arg(delay_seconds)::int)
WHERE id = sqlc.arg(id) AND lease = sqlc.arg(lease_id)::uuid;
