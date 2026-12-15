-- name: LockStoreExit :one
SELECT singleton FROM stores WHERE singleton FOR NO KEY UPDATE;

-- name: GetStoreExit :one
SELECT (SELECT store_id FROM public.store_identity) AS id,COALESCE(e.phase,'connected')::text AS phase,COALESCE(e.last_error,'')::text AS last_error
FROM stores s LEFT JOIN store_exit e ON true WHERE s.singleton;

-- name: BeginStoreExit :exec
WITH cancelled AS (UPDATE theme_schedules SET state='cancelled',last_error='store_exited',updated_at=now() WHERE state='pending')
INSERT INTO store_exit(singleton) VALUES (true) ON CONFLICT DO NOTHING;

-- name: ClearStoreExit :exec
DELETE FROM store_exit WHERE phase='disconnected';
