-- name: ChargeThemeObjects :execrows
-- The budget row has already been locked. The statement therefore samples the
-- UTC day after any competing transaction (including a midnight rollover).
WITH today AS (SELECT (statement_timestamp() AT TIME ZONE 'UTC')::date AS day)
UPDATE theme_write_limits SET budget_day=today.day,
 objects_used = sqlc.arg(objects)::int + CASE WHEN budget_day=today.day THEN objects_used ELSE 0 END,
 bytes_used = sqlc.arg(bytes)::bigint + CASE WHEN budget_day=today.day THEN bytes_used ELSE 0 END
FROM today WHERE sqlc.arg(objects)::int + CASE WHEN budget_day=today.day THEN objects_used ELSE 0 END <= sqlc.arg(max_objects)::int
 AND sqlc.arg(bytes)::bigint + CASE WHEN budget_day=today.day THEN bytes_used ELSE 0 END <= sqlc.arg(max_bytes)::bigint;

-- name: LockThemeBudget :exec
INSERT INTO theme_write_limits(singleton) VALUES (true)
ON CONFLICT(singleton) DO UPDATE SET singleton=EXCLUDED.singleton;

-- name: ThemeBudgetRetrySeconds :one
SELECT ceil(extract(epoch FROM (date_trunc('day',statement_timestamp(),'UTC')+interval '24 hours'-statement_timestamp())))::int AS seconds;

-- name: AcquireThemeUpload :execrows
-- One processing lease per database. A stale release cannot clear a later lease.
INSERT INTO theme_write_limits(ticket, queued_at, active, expires_at)
VALUES (@ticket, clock_timestamp(), true, clock_timestamp()+interval '2 minutes')
ON CONFLICT(singleton) DO UPDATE SET ticket=excluded.ticket, queued_at=excluded.queued_at,
 active=true, expires_at=excluded.expires_at
WHERE theme_write_limits.ticket IS NULL OR theme_write_limits.expires_at<=clock_timestamp();

-- name: ReleaseThemeUploadAdmission :exec
UPDATE theme_write_limits SET ticket=NULL,queued_at=NULL,expires_at=NULL,active=false WHERE ticket = sqlc.arg(ticket);
