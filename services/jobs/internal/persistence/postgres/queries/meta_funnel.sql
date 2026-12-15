-- name: DueFunnelStores :many
SELECT store_id FROM public.store_identity WHERE EXISTS(SELECT FROM meta_funnel_events WHERE due_at <= now() OR expires_at <= now());

-- name: PruneStoreFunnel :exec
DELETE FROM meta_funnel_events WHERE (expires_at<=now() OR created_at<=now()-interval '24 hours' OR (attempts>=5 AND due_at<=now()));

-- name: ClaimFunnel :execrows
WITH due AS (
 SELECT event_id FROM meta_funnel_events WHERE due_at<=now() AND attempts<5
 ORDER BY priority DESC,created_at,event_id LIMIT 1000 FOR UPDATE SKIP LOCKED
)
UPDATE meta_funnel_events e SET lease=sqlc.arg(lease)::uuid,attempts=attempts+1,
 due_at=now()+interval '1 minute' * (1 << attempts)
WHERE e.event_id IN(SELECT event_id FROM due);

-- name: ReadFunnelForDispatch :many
SELECT e.payload FROM meta_funnel_events e JOIN meta_conversion_settings s USING(singleton)
WHERE e.lease=sqlc.arg(lease)::uuid AND s.revision=sqlc.arg(revision)::uuid AND s.enabled AND s.state<>'needs_token'
 AND e.expires_at>now() AND e.created_at>now()-interval '24 hours' ORDER BY e.event_id;

-- name: FinishFunnel :exec
SELECT meta_funnel_finish(sqlc.arg(lease)::uuid,sqlc.arg(sent)::boolean);

-- name: PruneFunnelReceipts :exec
DELETE FROM meta_funnel_receipts WHERE seen_at<=now()-interval '30 minutes';

-- name: PruneFunnelDaily :exec
DELETE FROM meta_funnel_daily WHERE day < (now() AT TIME ZONE 'UTC')::date-29;

-- name: ReleaseFunnel :exec
UPDATE meta_funnel_events SET lease=NULL WHERE lease=sqlc.arg(lease)::uuid;
