-- name: GetThemeSchedule :one
SELECT * FROM theme_schedules WHERE id=$1;

-- name: ListThemeSchedules :many
SELECT * FROM theme_schedules  ORDER BY (state='pending') DESC,created_at DESC,id LIMIT 20;

-- name: HasPendingThemeSchedule :one
SELECT EXISTS(SELECT 1 FROM theme_schedules WHERE state='pending')::boolean;

-- name: CreateThemeSchedule :one
INSERT INTO theme_schedules(id,theme_id,revision_id,theme_version,request,request_hash,requires_custom_data,run_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING *;

-- name: CancelThemeSchedule :one
UPDATE theme_schedules SET state='cancelled',last_error='',updated_at=now() WHERE id=$1 AND state='pending' RETURNING *;
