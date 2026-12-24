-- Delivery of store topics to webhooks (application-events.md): the consumer's receipt and fan-out, and
-- the delivery rounds of webhooks' rows (application_installations, app_event_deliveries with
-- application_id). Installed apps of the app platform are fanned out and delivered by its own module in
-- the same table until the platform is deleted (G8).

-- name: TakePurchaseEvents :many
-- Claim and record publication in the transaction that appends deliveries.
-- A bus replay may name a row but cannot supply any of its payload.
WITH pending AS MATERIALIZED (
 SELECT e.id,e.contract_id,e.version,e.kind,e.created_at,i.store_id,
        coalesce(e.cycle,0)::integer AS cycle,coalesce(y.order_id,0)::bigint AS order_id
 FROM commerce.purchase_events e
 CROSS JOIN commerce.purchase_settings s CROSS JOIN public.store_identity i
 LEFT JOIN commerce.purchase_cycles y ON (y.contract_id,y.cycle)=(e.contract_id,e.cycle)
 WHERE e.published_at IS NULL AND s.extensions AND NOT s.quarantined
   AND NOT EXISTS (SELECT FROM public.store_restore_state WHERE quarantined)
   AND (sqlc.narg(event_id)::uuid IS NULL OR (e.id=sqlc.narg(event_id)::uuid AND i.store_id=sqlc.narg(store_id)::uuid))
 ORDER BY e.created_at,e.id LIMIT 32 FOR UPDATE OF e SKIP LOCKED FOR SHARE OF s
), acknowledged AS (
 UPDATE commerce.purchase_events e SET published_at=now()
 FROM pending p WHERE p.id=e.id RETURNING e.id
)
SELECT p.id,p.contract_id,p.version,p.kind,p.created_at,p.store_id,p.cycle,p.order_id
FROM pending p JOIN acknowledged a ON a.id=p.id ORDER BY p.created_at,p.id;

-- name: SupportAlertStore :one
SELECT i.store_id FROM public.store_identity i
WHERE EXISTS (SELECT FROM public.app_event_applications a WHERE 'support.alert'=ANY(a.topics))
 AND NOT EXISTS (SELECT FROM public.store_restore_state WHERE quarantined)
 AND NOT EXISTS (SELECT FROM public.store_exit);

-- name: ConsumeAppEvent :execrows
-- The apps consumer's receipt; a deleted store records nothing.
INSERT INTO event_consumptions(event_id, consumer)
SELECT sqlc.arg(event_id), 'apps' WHERE EXISTS (SELECT 1 FROM public.store_identity WHERE store_id = sqlc.arg(store_id))
ON CONFLICT DO NOTHING;

-- Active, configured custom applications.
-- name: AppEventApplications :many
SELECT id, revision, topics FROM application_installations
WHERE desired_state = 'active' AND config IS NOT NULL AND topics<>ARRAY['app.uninstalled']
ORDER BY id FOR NO KEY UPDATE;

-- One delivery per subscribing custom application, unless its queue holds 1000 unresolved deliveries
-- already; such an application shows which event it missed. A redelivered event adds nothing.
-- name: QueueApplicationEvents :exec
WITH incoming AS (
  SELECT sqlc.arg(body)::text AS original,
         CASE WHEN sqlc.arg(topic)::text IN ('order.created','order.paid','order.fulfilled','order.cancelled','order.refunded')
              THEN (sqlc.arg(body)::text::jsonb #>> '{resource,id}')::bigint END AS order_id
), totals AS (
  SELECT a.discount_id, sum(a.amount_minor) AS amount_minor, count(*) AS line_count
  FROM incoming i JOIN commerce.order_lines l ON l.order_id=i.order_id
  JOIN commerce.order_discount_allocations a ON a.order_line_id=l.id
  GROUP BY a.discount_id
), entries AS (
  SELECT t.discount_id, jsonb_build_object('rule_id',t.discount_id,'amount_minor',t.amount_minor,
         'line_count',t.line_count,'code',c.code) AS entry
  FROM totals t CROSS JOIN incoming i
  LEFT JOIN commerce.discount_redemptions r ON r.order_id=i.order_id AND r.discount_id=t.discount_id
  LEFT JOIN commerce.discount_codes c ON c.id=r.code_id
), sizes AS (
  SELECT e.*,sum(octet_length(e.entry::text)+2) OVER (ORDER BY e.discount_id) AS bytes
  FROM entries e
), envelope AS (
  SELECT CASE WHEN count(s.discount_id)=0 THEN i.original ELSE (i.original::jsonb ||
    jsonb_build_object('discount_allocations',coalesce(jsonb_agg(s.entry ORDER BY s.discount_id)
      FILTER (WHERE s.bytes <= 16384-octet_length(i.original)-512),'[]'::jsonb),
      'allocations_truncated',bool_or(s.bytes > 16384-octet_length(i.original)-512),
      'allocations_path','/api/public/v1/orders/' || i.order_id || '/discount-allocations'))::text END AS body
  FROM incoming i LEFT JOIN sizes s ON true GROUP BY i.original,i.order_id
), target AS (
  SELECT t.id, t.revision, (SELECT count(*) FROM (SELECT 1 FROM app_event_deliveries q WHERE q.application_id=t.id AND q.state IN ('pending','retry','sending') LIMIT 1000) n) < 1000 AS fits
  FROM (SELECT unnest(sqlc.arg(applications)::uuid[]) AS id, unnest(sqlc.arg(revisions)::bigint[]) AS revision) t),
 queued AS (
  INSERT INTO app_event_deliveries(event_id,application_id,revision,topic,body,state,next_attempt_at,deadline_at,created_at,updated_at)
  SELECT sqlc.arg(event_id)::uuid,t.id,t.revision,sqlc.arg(topic)::text,CASE WHEN EXISTS (SELECT FROM application_installations h JOIN external_apps k ON k.token_id=h.token_id WHERE h.id=t.id) THEN sqlc.arg(body)::text ELSE envelope.body END,'pending',sqlc.arg(now)::timestamptz,sqlc.arg(deadline_at)::timestamptz,sqlc.arg(now)::timestamptz,sqlc.arg(now)::timestamptz
  FROM target t CROSS JOIN envelope WHERE t.fits
  ON CONFLICT DO NOTHING RETURNING id)
UPDATE application_installations x SET warning_event_id=sqlc.arg(event_id)::uuid,warning_at=sqlc.arg(now)::timestamptz
FROM target t WHERE x.id=t.id AND NOT t.fits;

-- Out of attempts (failed) or past the round's deadline (expired). A row that was being sent when its
-- worker died is judged once its lease is over.
-- name: ExpireApplicationDeliveries :exec
WITH finished AS (
UPDATE app_event_deliveries d SET finished_at=sqlc.arg(now),lease_until=NULL,updated_at=sqlc.arg(now),
 state=CASE WHEN deadline_at<=sqlc.arg(now) THEN 'expired' ELSE 'failed' END,
 reason=CASE WHEN deadline_at<=sqlc.arg(now) THEN 'deadline' ELSE 'attempt_limit' END
WHERE application_id IS NOT NULL AND (state IN ('pending','retry') OR (state='sending' AND lease_until<=sqlc.arg(now))) AND (deadline_at<=sqlc.arg(now) OR attempts>=sqlc.arg(max_attempts))
 RETURNING d.application_id,d.revision,d.topic,d.state,d.updated_at
)
UPDATE application_installations x SET desired_state='removed',config=NULL,
 revision=x.revision+1,updated_at=f.updated_at
FROM finished f WHERE f.application_id=x.id AND f.revision=x.revision
 AND f.topic='app.uninstalled' AND f.state IN ('failed','expired','accepted','cancelled')
 AND x.desired_state='paused' AND x.topics=ARRAY['app.uninstalled']
 AND EXISTS (SELECT FROM external_apps a WHERE a.token_id=x.token_id AND a.state='uninstalled');

-- Claims take turns: every claim takes this lock in its transaction first, so under READ COMMITTED its
-- statement's snapshot sees each claim committed before it. Without it, two replicas' claims can run
-- on the same snapshot: neither sees the other's rows in flight, and SKIP LOCKED hands one a pair's
-- older delivery and the other its newer one.
-- name: LockApplicationDeliveryClaims :exec
SELECT pg_advisory_xact_lock(hashtextextended('app-delivery-claims', 0));

-- Takes due custom-application deliveries in turns over (store, application) pairs and counts the
-- attempt: the pairs after the caller's cursor, in key order, at most per_pair deliveries each (their
-- oldest), batch in all, leaving out the applications in skip_targets (their endpoint's host stopped
-- answering in this sweep; their rows are not touched), and the pairs with a delivery in flight (sending
-- under a live lease: another replica's sweep; the claim must run after LockApplicationDeliveryClaims
-- to see it), so a pair's newer delivery is not sent while an older one is out. One pair's backlog or dead endpoint takes
-- per_pair places a turn, never the others'. The due test is repeated at the level that locks: a row
-- another worker claimed after this statement's snapshot fails it there and is skipped, not sent twice.
-- Rows come in key order, oldest first within a pair, with the state and lease they had, so a delivery
-- that is not sent can be given back as it was (ReleaseAppDeliveries). With each comes the sealed
-- destination and whether it still applies: the application is active and configured at the
-- delivery's revision.
-- ponytail: the ranking sorts every due row after the cursor (at most 1000 per application, the queue
-- cap). If claims show up in timings, add a partial index on (application_id,
-- next_attempt_at) for the due states.
-- name: ClaimApplicationDeliveries :many
WITH ranked AS (
  SELECT e.id, row_number() OVER (PARTITION BY e.application_id ORDER BY e.next_attempt_at, e.id) AS turn
  FROM app_event_deliveries e
  WHERE e.application_id IS NOT NULL AND ((e.state IN ('pending','retry') AND e.next_attempt_at<=sqlc.arg(now)) OR (e.state='sending' AND e.lease_until<=sqlc.arg(now)))
   AND e.application_id > sqlc.arg(after_target)::uuid
   AND NOT (e.application_id = ANY(COALESCE(sqlc.arg(skip_targets)::uuid[], '{}')))
   AND NOT EXISTS (SELECT 1 FROM app_event_deliveries b WHERE b.application_id=e.application_id AND b.state='sending' AND b.lease_until>sqlc.arg(now))),
 due AS (
  SELECT e.id, e.state AS prior_state, e.lease_until AS prior_lease, r.turn FROM app_event_deliveries e JOIN ranked r ON r.id=e.id
  WHERE r.turn<=sqlc.arg(per_pair)::bigint AND ((e.state IN ('pending','retry') AND e.next_attempt_at<=sqlc.arg(now)) OR (e.state='sending' AND e.lease_until<=sqlc.arg(now)))
  ORDER BY e.application_id, r.turn LIMIT sqlc.arg(batch)
  FOR UPDATE OF e SKIP LOCKED),
 claimed AS (
  UPDATE app_event_deliveries d SET state='sending',attempts=d.attempts+1,total_attempts=d.total_attempts+1,lease_until=sqlc.arg(lease_until),updated_at=sqlc.arg(now)
  FROM due WHERE d.id=due.id
  RETURNING d.id,d.event_id,d.application_id,d.revision,d.topic,d.body,d.attempts,d.round,d.deadline_at,d.lease_until,due.prior_state,due.prior_lease,due.turn)
SELECT (SELECT store_id FROM public.store_identity) AS store_id, c.id,c.event_id,c.application_id::uuid AS application_id,c.revision,c.topic,COALESCE(c.body,'')::text AS body,c.attempts,c.round,c.deadline_at,c.lease_until,
 c.prior_state::text AS prior_state, c.prior_lease,
 x.config AS config,a.client_id,a.metadata,
 (x.config IS NOT NULL AND x.revision=c.revision AND (
    (x.desired_state='active' AND c.topic<>'app.uninstalled' AND x.topics<>ARRAY['app.uninstalled']
       AND (c.topic<>'support.alert' OR (
         c.topic=ANY(x.topics)
         AND NOT EXISTS (SELECT FROM public.store_restore_state WHERE quarantined)
         AND NOT EXISTS (SELECT FROM public.store_exit)))
       AND (NOT starts_with(c.topic,'purchase_contract.') OR (
         c.topic=ANY(x.topics) AND EXISTS(SELECT FROM commerce.purchase_settings WHERE extensions AND NOT quarantined)
         AND NOT EXISTS (SELECT FROM public.store_restore_state WHERE quarantined))))
    OR (x.desired_state='paused' AND x.topics=ARRAY['app.uninstalled'] AND c.topic='app.uninstalled'
        AND c.round=1 AND a.state IS NOT NULL AND a.state='uninstalled')
 ))::boolean AS current
FROM claimed c
LEFT JOIN application_installations x ON x.id=c.application_id
LEFT JOIN external_apps a ON a.token_id=x.token_id
ORDER BY c.application_id, c.turn;

-- Gives claimed deliveries that were not sent back as they were before the claim: state and lease, and
-- the attempt the claim counted is taken back. Only the claim that took a row can (still sending, same
-- attempt and round). Installed apps' rows too.
-- name: ReleaseAppDeliveries :execrows
UPDATE app_event_deliveries d SET state=r.prior_state,
 lease_until=r.prior_lease,
 attempts=d.attempts-1,total_attempts=d.total_attempts-1,updated_at=sqlc.arg(now)
FROM (SELECT unnest(sqlc.arg(ids)::uuid[]) AS id, unnest(sqlc.arg(attempts)::int[]) AS attempts, unnest(sqlc.arg(rounds)::int[]) AS round,
  unnest(sqlc.arg(prior_states)::text[]) AS prior_state, unnest(sqlc.arg(prior_leases)::timestamptz[]) AS prior_lease) r
WHERE d.id=r.id AND d.state='sending' AND d.attempts=r.attempts AND d.round=r.round;

-- Only the attempt that was claimed may record its outcome (installed apps' rows too: the cloud module).
-- name: FinishAppDelivery :exec
WITH finished AS (
UPDATE app_event_deliveries d SET state=sqlc.arg(state),reason=sqlc.arg(reason),last_status=sqlc.narg(last_status),next_attempt_at=sqlc.arg(next_attempt_at),finished_at=sqlc.narg(finished_at),lease_until=NULL,updated_at=sqlc.arg(now)
WHERE d.id=sqlc.arg(id) AND state='sending' AND attempts=sqlc.arg(attempts) AND round=sqlc.arg(round)
 RETURNING d.application_id,d.revision,d.topic,d.state,d.updated_at
)
UPDATE application_installations x SET desired_state='removed',config=NULL,
 revision=x.revision+1,updated_at=f.updated_at
FROM finished f WHERE f.application_id=x.id AND f.revision=x.revision
 AND f.topic='app.uninstalled' AND f.state IN ('failed','expired','accepted','cancelled')
 AND x.desired_state='paused' AND x.topics=ARRAY['app.uninstalled']
 AND EXISTS (SELECT FROM external_apps a WHERE a.token_id=x.token_id AND a.state='uninstalled');

-- Retention: finished custom-application deliveries a month after they finished (an owner can retry a
-- failed one for 30 days from its creation).
-- name: PruneApplicationDeliveries :exec
DELETE FROM app_event_deliveries WHERE id IN (
    SELECT d.id FROM app_event_deliveries d
    WHERE d.application_id IS NOT NULL AND d.state IN ('accepted','failed','expired','cancelled') AND d.finished_at < sqlc.arg(before)
    ORDER BY d.finished_at
    LIMIT 1000
);

-- A later item in the batch can lose its claim or grant during an earlier send.
-- No row means the worker no longer owns this attempt.
-- name: CheckApplicationSend :one
SELECT (x.config IS NOT NULL AND x.revision=d.revision AND (
    (x.desired_state='active' AND d.topic<>'app.uninstalled' AND x.topics<>ARRAY['app.uninstalled']
       AND (NOT starts_with(d.topic,'purchase_contract.') OR (
         d.topic=ANY(x.topics) AND EXISTS(SELECT FROM commerce.purchase_settings WHERE extensions AND NOT quarantined)
         AND NOT EXISTS (SELECT FROM public.store_restore_state WHERE quarantined))))
    OR (x.desired_state='paused' AND x.topics=ARRAY['app.uninstalled'] AND d.topic='app.uninstalled'
        AND d.round=1 AND a.state IS NOT NULL AND a.state='uninstalled')
 ))::boolean AS current
FROM app_event_deliveries d
JOIN application_installations x ON x.id=d.application_id
LEFT JOIN external_apps a ON a.token_id=x.token_id
WHERE d.id=sqlc.arg(id) AND d.application_id=sqlc.arg(application_id)::uuid
 AND d.state='sending' AND d.round=sqlc.arg(round) AND d.attempts=sqlc.arg(attempts)
 AND d.revision=sqlc.arg(revision)
 AND d.lease_until=sqlc.arg(lease_until) AND d.lease_until>sqlc.arg(now)::timestamptz;
