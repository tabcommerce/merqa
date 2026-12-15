-- Events a platform event bus consumer can never process (modules/eventquarantine).

-- The store is kept only if it exists, so a deleted or made-up store never fails the write. The same
-- event at the same consumer is recorded once, however often it is delivered again.
-- name: QuarantineEvent :execrows
INSERT INTO event_quarantine(consumer, event_id, scope, class, error, payload_sha256, created_at)
VALUES (sqlc.arg(consumer), sqlc.arg(event_id), CASE WHEN EXISTS (SELECT FROM public.store_identity WHERE store_id = sqlc.narg(store_id)::uuid) THEN 'store' ELSE 'platform' END, sqlc.arg(class), sqlc.arg(error), sqlc.arg(payload_sha256), sqlc.arg(now))
ON CONFLICT (consumer, event_id) DO NOTHING;

-- Retention: one batch of rows older than the cutoff, oldest first.
-- name: PruneEventQuarantine :execrows
DELETE FROM event_quarantine WHERE (consumer, event_id) IN (
    SELECT q.consumer, q.event_id FROM event_quarantine q WHERE q.created_at < sqlc.arg(before) ORDER BY q.created_at LIMIT sqlc.arg(max_rows)
);

-- What operators are told: rows held per consumer, every store.
-- name: CountEventQuarantine :many
SELECT consumer, count(*)::bigint AS count FROM event_quarantine GROUP BY consumer ORDER BY consumer;

-- Replay (eventquarantine.Replayer): the row an operator asked to process again, locked for the length
-- of the replay so a second replay of it waits its turn elsewhere instead of running the handler too.
-- name: LockQuarantinedEvent :one
SELECT consumer, event_id, scope, class, error, payload_sha256 FROM event_quarantine
WHERE consumer = sqlc.arg(consumer) AND event_id = sqlc.arg(event_id)
FOR UPDATE SKIP LOCKED;

-- The replay succeeded: the event is processed and leaves the quarantine.
-- name: ForgetQuarantinedEvent :exec
DELETE FROM event_quarantine WHERE consumer = sqlc.arg(consumer) AND event_id = sqlc.arg(event_id);

-- The replay did not succeed: why, when, and (after a deterministic failure) the new class and error.
-- name: RecordEventReplay :exec
UPDATE event_quarantine SET class = sqlc.arg(class), error = sqlc.arg(error), replay_outcome = sqlc.arg(outcome)::text, replayed_at = sqlc.arg(now)::timestamptz, replay_queued_at = NULL
WHERE consumer = sqlc.arg(consumer) AND event_id = sqlc.arg(event_id);
