-- name: ListVerifiedConnectionsForJob :many
SELECT st.store_id FROM public.store_identity st
LEFT JOIN store_job_status s ON s.job=$1
WHERE NOT EXISTS(SELECT FROM store_exit e)
 AND (s.consecutive_failures IS NULL OR s.consecutive_failures<3 OR
 s.last_run_at <= now()-make_interval(secs=>least(3600,30*power(2,least(s.consecutive_failures-3,7)))::integer))
ORDER BY s.last_run_at + CASE WHEN s.last_slow THEN interval '1 minute' ELSE interval '0' END NULLS FIRST,st.store_id;

-- name: RecordJobRun :one
-- One store visit's outcome; returns the failure streak before and after.
WITH previous AS (
    SELECT consecutive_failures FROM store_job_status WHERE job = sqlc.arg('job')
)
INSERT INTO store_job_status AS s (job, last_run_at, last_ok_at, consecutive_failures, last_error, last_slow, reconcile_pending, activity_at, sweep_started_at)
VALUES (sqlc.arg('job'), coalesce(sqlc.narg('visited_at')::timestamptz,now()),
    CASE WHEN sqlc.arg('ok')::bool THEN coalesce(sqlc.narg('visited_at')::timestamptz,now()) END,
    CASE WHEN sqlc.arg('ok')::bool THEN 0 ELSE 1 END, sqlc.narg('error'), sqlc.arg('slow')::bool, sqlc.narg('pending')::boolean, sqlc.narg('activity_at')::timestamptz, sqlc.narg('sweep_started_at')::timestamptz)
ON CONFLICT (job) DO UPDATE SET
    last_run_at = CASE WHEN sqlc.arg('skipped')::bool AND s.consecutive_failures>0 THEN s.last_run_at ELSE EXCLUDED.last_run_at END,
    last_ok_at = CASE WHEN sqlc.arg('skipped')::bool THEN s.last_ok_at WHEN sqlc.arg('ok')::bool THEN EXCLUDED.last_ok_at ELSE s.last_ok_at END,
    consecutive_failures = CASE WHEN sqlc.arg('skipped')::bool THEN s.consecutive_failures WHEN sqlc.arg('ok')::bool THEN 0 ELSE s.consecutive_failures + 1 END,
    last_error = CASE WHEN sqlc.arg('skipped')::bool AND s.consecutive_failures>0 THEN s.last_error ELSE EXCLUDED.last_error END, last_slow = EXCLUDED.last_slow,
    reconcile_pending = coalesce(EXCLUDED.reconcile_pending, nullif(s.reconcile_pending,false)), activity_at = greatest(s.activity_at, EXCLUDED.activity_at),
    sweep_started_at = EXCLUDED.sweep_started_at
RETURNING s.consecutive_failures, COALESCE((SELECT consecutive_failures FROM previous), 0)::integer AS previous_failures;

-- name: ListRecentSlowVisits :many
-- Caller-selected batches keep their business due order within each group.
SELECT (SELECT store_id FROM public.store_identity) AS store_id FROM store_job_status
WHERE job = sqlc.arg('job') AND (SELECT store_id FROM public.store_identity) = ANY(sqlc.arg('stores')::uuid[])
  AND last_slow AND last_run_at > sqlc.arg('since');
