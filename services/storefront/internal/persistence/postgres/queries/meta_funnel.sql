-- name: EnqueueFunnel :one
SELECT meta_funnel_enqueue(sqlc.arg(event_id)::text,sqlc.arg(visitor)::text,sqlc.arg(priority)::integer,sqlc.arg(payload)::jsonb,sqlc.narg(deadline)::timestamptz)::boolean AS accepted;

-- name: WithdrawFunnel :exec
DELETE FROM meta_funnel_events WHERE visitor=$1;
