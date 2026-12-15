-- name: LockMetaConversions :exec
-- Short state transitions only; no Meta request runs while this transaction lock is held.
SELECT pg_advisory_xact_lock(704132003, hashtext((SELECT store_id FROM public.store_identity)::uuid::text));

-- name: GetConversionSettings :one
SELECT * FROM meta_conversion_settings;

-- name: SetConversionSettings :exec
INSERT INTO meta_conversion_settings(pixel_id,sealed_token,enabled,test_event_code,state,last_error)
VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT(singleton) DO UPDATE SET pixel_id=excluded.pixel_id,sealed_token=excluded.sealed_token,
 enabled=excluded.enabled,test_event_code=excluded.test_event_code,state=excluded.state,last_error=excluded.last_error,revision=gen_random_uuid();

-- name: DeleteConversionSettings :exec
DELETE FROM meta_conversion_settings;

-- name: ConversionCacheChanged :exec
INSERT INTO edge_cache_state(generation) VALUES(1)
ON CONFLICT(singleton) DO UPDATE SET generation=edge_cache_state.generation+1;

-- name: SetConversionDeliveryState :exec
UPDATE meta_conversion_deliveries SET
 state=CASE WHEN event_time <= now()-interval '7 days' THEN 'skipped' ELSE sqlc.arg(new_state)::text END,
 last_error=CASE WHEN event_time <= now()-interval '7 days' THEN 'too_old' ELSE sqlc.arg(reason)::text END,
 updated_at=now()
WHERE state IN ('pending','held');

-- name: CountConversionDeliveries :many
SELECT state,count(*)::bigint AS total FROM meta_conversion_deliveries WHERE event_time >= now()-interval '30 days' GROUP BY state;

-- name: CountSentFunnel :one
SELECT COALESCE(sum(sent),0)::bigint FROM meta_funnel_daily WHERE day >= (now() AT TIME ZONE 'UTC')::date-29;

-- name: SetFunnelEvents :exec
UPDATE meta_conversion_settings SET funnel_events=sqlc.arg(events)::text[];

-- name: RejectSavedDatasetToken :exec
WITH refused AS (
 UPDATE meta_conversion_settings s SET state='needs_token',last_error='invalid_token'
 WHERE s.revision=$1 RETURNING 1
)
UPDATE meta_conversion_deliveries SET state='held',last_error='needs_token',updated_at=now()
WHERE EXISTS(SELECT FROM refused) AND state='pending';
