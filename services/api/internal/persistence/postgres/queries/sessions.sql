-- name: SessionsDroppedBetween :one
-- Session counts the platform dropped undelivered (packages/contracts/analytics.md).
SELECT COALESCE(sum(sessions),0)::bigint AS sessions FROM session_drops
WHERE day BETWEEN sqlc.arg(start_day)::date AND sqlc.arg(end_day)::date;
