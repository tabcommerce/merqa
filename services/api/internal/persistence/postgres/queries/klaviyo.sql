-- name: SaveKlaviyoSettings :exec
INSERT INTO klaviyo_settings(sealed_api_key,sealing_key_id,list_id,enabled,verified_at,account_name)
VALUES ($1,$2,NULLIF(sqlc.arg(list)::text,''),$3,now(),sqlc.arg(account_name))
ON CONFLICT(singleton) DO UPDATE SET account_name=excluded.account_name,sealed_api_key=excluded.sealed_api_key,sealing_key_id=excluded.sealing_key_id,list_id=excluded.list_id,enabled=excluded.enabled,verified_at=now();

-- name: ReadKlaviyoSettings :one
SELECT sealed_api_key,account_name,enabled,coalesce(list_id,'')::text AS list,verified_at FROM klaviyo_settings;

-- name: KlaviyoActivity :many
SELECT event_id,kind,status,attempts,created_at,updated_at,next_attempt_at,last_error FROM klaviyo_deliveries d
WHERE d.created_at >= now()-interval '30 days' AND (cardinality(sqlc.arg(statuses)::text[])=0 OR status=ANY(sqlc.arg(statuses)::text[]))
AND (sqlc.arg(cursor_id)::text='' OR (created_at,event_id)<(SELECT c.created_at,c.event_id FROM klaviyo_deliveries c WHERE c.event_id=sqlc.arg(cursor_id)))
ORDER BY d.created_at DESC,d.event_id DESC LIMIT 51;

-- name: KlaviyoCounts :many
SELECT status,count(*) AS total FROM klaviyo_deliveries WHERE created_at>=now()-interval '30 days' GROUP BY status;

-- name: DisconnectKlaviyo :exec
DELETE FROM klaviyo_settings;

-- name: LockKlaviyoSettings :exec
SELECT pg_advisory_xact_lock(hashtextextended('klaviyo_settings',0));
