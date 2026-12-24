-- name: PruneMessages :exec
DELETE FROM commerce.support_messages WHERE (conversation_id,seq) IN (
 SELECT conversation_id,seq FROM commerce.support_messages
 WHERE created_at<=(SELECT commerce.support_cutoff(now())::timestamptz) ORDER BY created_at LIMIT 2000);

-- name: PruneConversations :exec
DELETE FROM commerce.support_conversations c
WHERE c.id IN (SELECT id FROM commerce.support_conversations WHERE last_at<=(SELECT commerce.support_cutoff(now())::timestamptz)
 ORDER BY last_at LIMIT 500)
AND c.last_at<=(SELECT commerce.support_cutoff(now())::timestamptz)
AND NOT EXISTS (SELECT FROM commerce.support_messages WHERE conversation_id=c.id);

-- name: ClaimFiles :many
UPDATE commerce.support_files SET retry_at=now()+interval '10 minutes'
WHERE id IN (SELECT id FROM commerce.support_files WHERE greatest(expires_at,retry_at)<=now()
 ORDER BY greatest(expires_at,retry_at) LIMIT 32 FOR UPDATE SKIP LOCKED) RETURNING id;

-- name: ForgetFiles :exec
DELETE FROM commerce.support_files WHERE id=ANY($1::uuid[]) AND expires_at<=now();

-- name: SampleUsage :exec
-- PostgreSQL skips the aggregate subqueries on later sweeps the same day.
INSERT INTO commerce.support_usage AS u(day,sampled_at,text_bytes,attachment_bytes)
SELECT (now() AT TIME ZONE 'UTC')::date,now(),
 (SELECT coalesce(sum(octet_length(body)),0) FROM commerce.support_messages
    WHERE created_at>(SELECT commerce.support_cutoff(now())::timestamptz)),
 (SELECT coalesce(sum(size_bytes),0) FROM commerce.support_files WHERE expires_at>now())
WHERE NOT EXISTS (SELECT FROM commerce.support_usage WHERE day=(now() AT TIME ZONE 'UTC')::date AND sampled_at IS NOT NULL)
AND (EXISTS (SELECT FROM commerce.support_messages) OR EXISTS (SELECT FROM commerce.support_files))
ON CONFLICT(day) DO UPDATE SET sampled_at=excluded.sampled_at,text_bytes=excluded.text_bytes,attachment_bytes=excluded.attachment_bytes
WHERE u.sampled_at IS NULL;

-- name: TrimUsage :exec
DELETE FROM commerce.support_usage WHERE day<(now() AT TIME ZONE 'UTC')::date-29;

-- name: PruneDaily :exec
DELETE FROM commerce.support_daily WHERE day<=(now() AT TIME ZONE 'UTC' - interval '13 months')::date;

-- name: DailyRollup :exec
-- Catch up one complete UTC day at a time. Suppress small cohorts permanently.
-- A conversation is counted once, starting with its first inbound of the day.
WITH boundary AS (
 SELECT greatest(
   (SELECT max(day)+1 FROM commerce.support_daily),
   (SELECT (min(created_at) AT TIME ZONE 'UTC')::date FROM commerce.support_messages
     WHERE created_at>(SELECT commerce.support_cutoff(now())::timestamptz)),
   (commerce.support_cutoff(now()) AT TIME ZONE 'UTC')::date+1
 ) AS d
 WHERE EXISTS (SELECT FROM commerce.support_messages WHERE created_at>(SELECT commerce.support_cutoff(now())::timestamptz))
), span AS (
 SELECT d FROM boundary WHERE d<(now() AT TIME ZONE 'UTC')::date
), events AS (
 SELECT m.conversation_id,m.created_at,m.action
 FROM commerce.support_messages m JOIN span s
 ON m.created_at >= (s.d::timestamp AT TIME ZONE 'UTC')
 AND m.created_at < ((s.d+1)::timestamp AT TIME ZONE 'UTC')
), starts AS (
 SELECT conversation_id,min(created_at) AS started FROM events WHERE action='message'
 GROUP BY conversation_id
), cohort AS (
 SELECT s.conversation_id,s.started,
 min(e.created_at) FILTER (WHERE e.action='reply') AS replied,
 min(e.created_at) FILTER (WHERE e.action='resolve') AS resolved
 FROM starts s JOIN events e ON e.conversation_id=s.conversation_id AND e.created_at>=s.started
 GROUP BY s.conversation_id,s.started
)
INSERT INTO commerce.support_daily(day,inquiries,replied,resolved,first_reply_seconds,handling_seconds)
SELECT span.d,
 CASE WHEN count(c.started)>=5 THEN count(c.started) ELSE 0 END,
 CASE WHEN count(c.started)>=5 THEN count(c.replied) ELSE 0 END,
 CASE WHEN count(c.started)>=5 THEN count(c.resolved) ELSE 0 END,
 CASE WHEN count(c.started)>=5 THEN coalesce(sum(extract(epoch FROM c.replied-c.started)),0)::bigint ELSE 0 END,
 CASE WHEN count(c.started)>=5 THEN coalesce(sum(extract(epoch FROM c.resolved-c.started)),0)::bigint ELSE 0 END
FROM span LEFT JOIN cohort c ON true GROUP BY span.d ON CONFLICT (day) DO NOTHING;

-- name: AlertOverdue :execrows
-- Aggregate one bounded batch into a single activity entry. No transcript or IDs.
WITH batch AS (
 SELECT w.conversation_id FROM commerce.support_waiting w
 JOIN commerce.support_conversations c ON c.id=w.conversation_id
 WHERE w.alerted_at IS NULL AND w.since<=now()-interval '15 minutes'
 AND c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz)
 ORDER BY w.since LIMIT 500 FOR UPDATE OF w SKIP LOCKED
), changed AS (
 UPDATE commerce.support_waiting SET alerted_at=now() WHERE conversation_id IN (SELECT conversation_id FROM batch)
 RETURNING 1
)
INSERT INTO public.audit_events(action,resource_type,resource_id,outcome)
SELECT 'support.overdue','support','inbox','succeeded' WHERE EXISTS(SELECT FROM changed);

-- name: AlertStale :execrows
WITH changed AS (
 UPDATE commerce.support_duty_tokens d SET offline_at=now()
 FROM public.integration_tokens t WHERE d.token_id=t.id AND d.offline_at IS NULL
 AND t.revoked_at IS NULL AND t.deleted_at IS NULL AND ARRAY['support.read','support.reply'] <@ t.scopes
 AND t.expires_at>now() AND coalesce(d.last_sync_at,d.started_at)<=now()-interval '15 minutes'
 AND NOT EXISTS(SELECT FROM commerce.support_duty WHERE paused)
 RETURNING 1
)
INSERT INTO public.audit_events(action,resource_type,resource_id,outcome)
SELECT 'support.offline','support','inbox','succeeded' WHERE EXISTS(SELECT FROM changed);

-- name: AlertExpiring :execrows
WITH changed AS (
 UPDATE commerce.support_duty_tokens d SET warned_expiry=t.expires_at
 FROM public.integration_tokens t WHERE d.token_id=t.id AND d.warned_expiry IS DISTINCT FROM t.expires_at
 AND t.revoked_at IS NULL AND t.deleted_at IS NULL AND ARRAY['support.read','support.reply'] <@ t.scopes
 AND t.expires_at>now() AND t.expires_at<=now()+interval '10 minutes'
 RETURNING 1
)
INSERT INTO public.audit_events(action,resource_type,resource_id,outcome)
SELECT 'support.expiring','support','inbox','succeeded' WHERE EXISTS(SELECT FROM changed);

-- name: AlertExpired :execrows
WITH changed AS (
 UPDATE commerce.support_duty_tokens d SET expired_at=t.expires_at
 FROM public.integration_tokens t WHERE d.token_id=t.id AND d.expired_at IS DISTINCT FROM t.expires_at
 AND t.revoked_at IS NULL AND t.deleted_at IS NULL AND ARRAY['support.read','support.reply'] <@ t.scopes
 AND t.expires_at<=now()
 RETURNING 1
)
INSERT INTO public.audit_events(action,resource_type,resource_id,outcome)
SELECT 'support.expired','support','inbox','succeeded' WHERE EXISTS(SELECT FROM changed);
