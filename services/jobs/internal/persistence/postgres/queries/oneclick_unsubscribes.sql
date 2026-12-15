-- name: ClaimOneClickUnsubscribes :many
-- Claim due requests in age order, honoring the local job's provider backoff.
WITH candidates AS (
 SELECT o.id,o.next_attempt_at FROM oneclick_unsubscribes o
 LEFT JOIN store_job_status b ON b.job = 'oneclick_unsubscribes'
 WHERE o.state IN ('pending','failed') AND o.next_attempt_at <= now()
 AND (b.consecutive_failures IS NULL OR b.consecutive_failures=0 OR b.last_error IS NULL
      OR NOT (b.last_error IN ('unreachable','no_connection') OR b.last_error ~ '^bridge_[0-9]+$')
      OR b.last_run_at <= now() - make_interval(secs=>LEAST(300,10*power(2,LEAST(b.consecutive_failures-1,5)))::integer))
 ORDER BY o.next_attempt_at,o.id LIMIT @max_rows::int
 FOR UPDATE OF o SKIP LOCKED
), picked AS (
 SELECT id,row_number() OVER (ORDER BY next_attempt_at,id)::int AS rank FROM candidates
)
UPDATE oneclick_unsubscribes u SET next_attempt_at=now()+interval '2 minutes'
FROM picked WHERE u.id=picked.id
RETURNING (SELECT store_id FROM public.store_identity) AS store_id,u.id,u.kind,u.state,u.sealed,u.attempts,u.bridge_attempts,u.first_attempt_at,u.created_at,picked.rank;

-- name: RecordOneClickOutcomes :exec
-- One store visit's outcomes in one statement, per request: its state (done or refused finish it and erase the
-- credential), when it is due next, whether it was tried and whether the try reached the Bridge (the retry
-- window runs from the first that did), and the Bridge's status. A request not tried this visit keeps its counts.
UPDATE oneclick_unsubscribes u SET
  state = o.state,
  finished_at = CASE WHEN o.state IN ('done', 'refused') THEN now() END,
  sealed = CASE WHEN o.state IN ('done', 'refused') THEN '\x'::bytea ELSE u.sealed END,
  next_attempt_at = o.next_attempt_at,
  attempts = u.attempts + CASE WHEN o.tried THEN 1 ELSE 0 END,
  bridge_attempts = u.bridge_attempts + CASE WHEN o.reached THEN 1 ELSE 0 END,
  first_attempt_at = CASE WHEN o.reached THEN COALESCE(u.first_attempt_at, now()) ELSE u.first_attempt_at END,
  last_status = CASE WHEN o.tried THEN o.last_status ELSE u.last_status END
FROM (SELECT unnest(@ids::uuid[]) AS id, unnest(@states::text[]) AS state, unnest(@next_attempts::timestamptz[]) AS next_attempt_at,
  unnest(@tried::boolean[]) AS tried, unnest(@reached::boolean[]) AS reached, unnest(@statuses::integer[]) AS last_status) o
WHERE u.id = o.id AND u.state IN ('pending', 'failed');

-- name: PruneOneClickUnsubscribes :execrows
DELETE FROM oneclick_unsubscribes WHERE id IN (
  SELECT f.id FROM oneclick_unsubscribes f WHERE f.created_at < sqlc.arg(before)::timestamptz LIMIT 500
);

-- name: MatchesUnsubscribeOrder :one
SELECT EXISTS(SELECT FROM commerce.orders o WHERE o.id = @order_id
 AND encode(sha256(convert_to(o.id::text || chr(10) || lower(trim(o.billing_address->>'email')) || chr(10) || o.order_key,'UTF8')),'hex') = @binding::text)::boolean;

-- name: ReviewOptOutRequested :one
-- A one-click unsubscribe from this purchase's review emails is waiting for, failing at, or got the Bridge's answer
-- (oneclick_unsubscribes_token).
SELECT EXISTS (
  SELECT 1 FROM oneclick_unsubscribes
  WHERE kind = 'reviews' AND token_hash = $1 AND state IN ('pending', 'failed', 'done')
)::boolean AS requested;

-- name: StoreServesHost :one
SELECT EXISTS (SELECT 1 FROM domains WHERE host = $1)::boolean AS serves;

-- name: NotificationReviewKey :one
-- The store's review token key, sealed for API and Jobs: a review email gets one-click headers only when its
-- unsubscribe link carries an unsubscribe-only token this key opens.
SELECT admin_key FROM review_settings;

-- name: PublishSealingKeys :exec
-- Jobs' sealing public keys (current first), written on every sweep.
INSERT INTO sealing_key_directory (service, public_keys, updated_at) VALUES ('jobs', sqlc.arg(public_keys), now())
ON CONFLICT (service) DO UPDATE SET public_keys = excluded.public_keys, updated_at = now();

-- name: ClearOneClickVisits :exec
-- A store with no request left to send is no longer failing this job (its last rows finished or were pruned).
UPDATE store_job_status s SET consecutive_failures = 0, last_error = NULL
WHERE s.job = 'oneclick_unsubscribes' AND s.consecutive_failures > 0
  AND NOT EXISTS (SELECT 1 FROM oneclick_unsubscribes o WHERE o.state IN ('pending', 'failed'));
