-- Webhooks of integrations (application-events.md): each application_installations row is one webhook
-- of the integration token_id names, with its callback URL and signing secret sealed in config. Its
-- deliveries are app_event_deliveries rows with application_id; Jobs sends them.

-- name: GetApplication :one
SELECT * FROM application_installations WHERE id=$1;

-- name: ListApplications :many
SELECT * FROM application_installations WHERE token_id IN (SELECT id FROM integration_tokens WHERE kind='owner') ORDER BY created_at DESC,id DESC LIMIT 200;

-- name: ListIntegrationWebhooks :many
SELECT * FROM application_installations WHERE token_id=$1 ORDER BY created_at DESC,id DESC LIMIT 200;

-- The topics an integration's webhooks hold: its scopes must keep covering them.
-- name: IntegrationWebhookTopics :many
SELECT DISTINCT unnest(topics)::text AS topic FROM application_installations WHERE token_id=$1 AND desired_state<>'removed';

-- Retention: webhooks removed before the cutoff go with their deliveries.
-- name: PruneRemovedWebhooks :exec
DELETE FROM application_installations WHERE desired_state='removed' AND updated_at<sqlc.arg(cutoff)::timestamptz;

-- name: CountApplications :one
SELECT count(*) FROM application_installations WHERE token_id IN (SELECT id FROM integration_tokens WHERE kind='owner');

-- The owner's active webhooks (application-events.md "Lifecycle": at most 50), not counting this one.
-- name: CountActiveSubscriptions :one
SELECT count(*) FROM application_installations a WHERE a.token_id IN (SELECT id FROM integration_tokens WHERE kind='owner') AND a.desired_state='active' AND a.config IS NOT NULL AND a.id<>sqlc.arg(application_id);

-- name: CreateApplication :one
INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at)
VALUES($1,$2,$3,$4,$5,$6,1,$7,$8,$8) RETURNING *;

-- name: CommandApplication :one
UPDATE application_installations SET name=$2,topics=$3,desired_state=$4,config=$5,revision=revision+1,updated_at=$6
WHERE id=$1 AND revision=$7 AND desired_state<>'removed' RETURNING *;

-- Every command ends the grant earlier deliveries were queued under: what waits is not sent. A send in
-- flight may finish; Jobs judges what it claims against the current revision too.
-- name: CancelApplicationDeliveries :exec
UPDATE app_event_deliveries SET state='cancelled',reason='grant_changed',finished_at=sqlc.arg(now),lease_until=NULL,updated_at=sqlc.arg(now)
WHERE application_id=sqlc.arg(application_id) AND revision<sqlc.arg(revision) AND state IN ('pending','retry');

-- Revoking an integration removes its webhooks: the sealed destinations are cleared and what waits is
-- not sent (the two statements run in the revocation's transaction).
-- name: RemoveIntegrationWebhooks :exec
UPDATE application_installations SET desired_state='removed',config=NULL,revision=revision+1,updated_at=sqlc.arg(now)
WHERE token_id=sqlc.arg(token_id) AND desired_state<>'removed';

-- name: CancelIntegrationDeliveries :exec
UPDATE app_event_deliveries d SET state='cancelled',reason='grant_changed',finished_at=sqlc.arg(now),lease_until=NULL,updated_at=sqlc.arg(now)
FROM application_installations a
WHERE a.token_id=sqlc.arg(token_id) AND d.application_id=a.id AND d.state IN ('pending','retry');

-- Delivery history, newest first, keyset by (created_at, id).
-- name: ListApplicationDeliveries :many
SELECT id,event_id,topic,state,attempts,total_attempts,created_at,updated_at,next_attempt_at,COALESCE(last_status,0)::int AS last_status,reason
FROM app_event_deliveries
WHERE application_id=sqlc.arg(application_id)
 AND (NOT sqlc.arg(paged)::boolean OR (created_at,id) < (sqlc.arg(before_created)::timestamptz, sqlc.arg(before_id)::uuid))
ORDER BY created_at DESC,id DESC LIMIT 101;

-- The owner's test notification: one per event ID, within the application's queue cap.
-- name: QueueApplicationTest :execrows
INSERT INTO app_event_deliveries(event_id,application_id,revision,topic,body,state,next_attempt_at,deadline_at,created_at,updated_at)
SELECT sqlc.arg(event_id)::uuid,sqlc.arg(application_id)::uuid,sqlc.arg(revision)::bigint,'app.test',sqlc.arg(body)::text,'pending',sqlc.arg(now)::timestamptz,sqlc.arg(deadline_at)::timestamptz,sqlc.arg(now)::timestamptz,sqlc.arg(now)::timestamptz
WHERE (SELECT count(*) FROM (SELECT 1 FROM app_event_deliveries q WHERE q.application_id=sqlc.arg(application_id)::uuid AND q.state IN ('pending','retry','sending') LIMIT 1000) n) < 1000
ON CONFLICT DO NOTHING;

-- name: ApplicationTestQueued :one
SELECT EXISTS(SELECT 1 FROM app_event_deliveries WHERE application_id=$1 AND event_id=$2) AS queued;

-- An owner retry: a failed or expired delivery under the current grant, within 30 days of its creation,
-- gets one new round with the same body and identity, never past those 30 days.
-- name: RetryApplicationDelivery :execrows
UPDATE app_event_deliveries SET state='pending',attempts=0,round=round+1,next_attempt_at=sqlc.arg(now),
 deadline_at=LEAST(sqlc.arg(now)::timestamptz+interval '24 hours',created_at+interval '30 days'),finished_at=NULL,lease_until=NULL,reason='owner_retry',updated_at=sqlc.arg(now)
WHERE application_id=sqlc.arg(application_id) AND id=sqlc.arg(id) AND revision=sqlc.arg(revision)
 AND state IN ('failed','expired') AND created_at>sqlc.arg(now)::timestamptz-interval '30 days';

-- Deliver now: a delivery waiting for its next attempt becomes due at once.
-- name: ExpediteApplicationDelivery :execrows
UPDATE app_event_deliveries SET next_attempt_at=sqlc.arg(now),updated_at=sqlc.arg(now)
WHERE application_id=sqlc.arg(application_id) AND id=sqlc.arg(id) AND state IN ('pending','retry');

-- name: ApplicationDeliveryExists :one
SELECT EXISTS(SELECT 1 FROM app_event_deliveries WHERE application_id=$1 AND id=$2) AS present;

-- The legacy creator FK requires a user even when the actor is a token.
-- Authorization and audit attribution use the installation's token_id.
-- name: AppWebhookCreator :one
SELECT user_id FROM memberships WHERE role='owner' AND suspended_at IS NULL ORDER BY user_id LIMIT 1 FOR SHARE;

-- name: CountAppWebhooks :one
SELECT count(*) AS identities, count(*) FILTER (WHERE desired_state<>'removed') AS live FROM application_installations WHERE token_id=$1;

-- Lock in the same order as event fan-out. The oldest eligible subscription
-- is the sole destination of the final event.
-- name: UninstallWebhooks :one
WITH locked AS MATERIALIZED (
 SELECT id,created_at,desired_state,config IS NOT NULL AS configured
 FROM application_installations a WHERE a.token_id= @token AND a.desired_state<>'removed'
 ORDER BY id FOR UPDATE
), chosen AS (
 SELECT id FROM locked WHERE desired_state='active' AND configured ORDER BY created_at,id LIMIT 1
), updated AS (
 UPDATE application_installations h SET
   desired_state=CASE WHEN c.id IS NULL THEN 'removed' ELSE 'paused' END,
   topics=CASE WHEN c.id IS NULL THEN h.topics ELSE ARRAY['app.uninstalled'] END,
   config=CASE WHEN c.id IS NULL THEN NULL ELSE h.config END,
   revision=h.revision+1,updated_at= @stamp::timestamptz
 FROM locked l LEFT JOIN chosen c USING(id) WHERE h.id=l.id
 RETURNING h.id,h.revision,h.desired_state
)
SELECT id,revision FROM updated WHERE desired_state='paused';

-- name: CancelUninstalledDeliveries :exec
UPDATE app_event_deliveries d SET state='cancelled',reason='grant_changed',
 finished_at= @stamp::timestamptz,lease_until=NULL,updated_at= @stamp
FROM application_installations h WHERE h.token_id= @token AND d.application_id=h.id
 AND d.state IN ('pending','retry','sending');

-- name: QueueUninstallNotice :exec
INSERT INTO app_event_deliveries(event_id,application_id,revision,topic,body,state,next_attempt_at,deadline_at,created_at,updated_at)
VALUES (@event::uuid,@hook::uuid,@revision::bigint,'app.uninstalled',@body::text,'pending',@stamp::timestamptz,@deadline::timestamptz,@stamp,@stamp);
