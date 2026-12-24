-- name: LastOrigin :one
SELECT o.* FROM commerce.support_origins o
JOIN commerce.support_messages m ON (m.conversation_id,m.seq)=(o.conversation_id,o.seq)
WHERE o.conversation_id=$1 AND o.seq<=$2 AND m.created_at>(SELECT commerce.support_cutoff(now())::timestamptz)
ORDER BY o.seq DESC LIMIT 1;

-- name: GetRecord :one
SELECT r.* FROM commerce.support_records r
JOIN commerce.support_messages m ON (m.conversation_id,m.seq)=(r.conversation_id,r.source_seq)
WHERE r.conversation_id=$1 AND m.created_at>(SELECT commerce.support_cutoff(now())::timestamptz);

-- name: SaveRecord :execrows
-- The calling transaction holds the conversation lock and has checked the
-- current revision. Ignore the source if it expired before the write.
INSERT INTO commerce.support_records
(conversation_id,source_seq,revision,actor_kind,actor_id,client_key,digest,
 reason,outcome,tags,summary,owner,due_at,status,task)
SELECT m.conversation_id,m.seq,sqlc.arg(revision)::bigint,sqlc.arg(actor_kind)::text,
 sqlc.arg(actor_id)::uuid,sqlc.arg(client_key)::text,sqlc.arg(digest)::bytea,
 sqlc.arg(reason)::text,sqlc.arg(outcome)::text,sqlc.arg(tags)::text[],
 sqlc.arg(summary)::text,sqlc.arg(owner)::text,sqlc.narg(due_at)::timestamptz,
 sqlc.arg(status)::text,sqlc.arg(task)::text
FROM commerce.support_messages m
WHERE m.conversation_id=sqlc.arg(id) AND m.seq=sqlc.arg(source_seq)
 AND m.created_at>(SELECT commerce.support_cutoff(now())::timestamptz)
ON CONFLICT (conversation_id) DO UPDATE SET
 source_seq=excluded.source_seq,revision=excluded.revision,
 actor_kind=excluded.actor_kind,actor_id=excluded.actor_id,
 client_key=excluded.client_key,digest=excluded.digest,
 reason=excluded.reason,outcome=excluded.outcome,tags=excluded.tags,
 summary=excluded.summary,owner=excluded.owner,due_at=excluded.due_at,
 status=excluded.status,task=excluded.task,updated_at=now();

-- name: Lookup :many
SELECT c.* FROM commerce.support_conversations c
WHERE (c.last_at,c.id)<(sqlc.arg(before_at)::timestamptz,sqlc.arg(before_id)::uuid)
 AND c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz)
 AND (NOT sqlc.arg(by_message)::boolean OR EXISTS (
   SELECT FROM commerce.support_messages m
   LEFT JOIN commerce.support_origins o ON (m.conversation_id,m.seq)=(o.conversation_id,o.seq)
   WHERE m.conversation_id=c.id AND m.created_at>(SELECT commerce.support_cutoff(now())::timestamptz)
     AND (sqlc.arg(customer_id)::bigint=0 OR m.customer_id=sqlc.arg(customer_id))
     AND (sqlc.arg(order_id)::bigint=0 OR m.order_id=sqlc.arg(order_id))
     AND (sqlc.arg(product_id)::bigint=0 OR o.product_id=sqlc.arg(product_id))
     AND (sqlc.arg(variant_id)::bigint=0 OR o.variant_id=sqlc.arg(variant_id))
     AND (sqlc.arg(market)::text='' OR o.market=sqlc.arg(market))
     AND (sqlc.arg(language)::text='' OR o.language=sqlc.arg(language))))
 AND (NOT sqlc.arg(by_record)::boolean OR EXISTS (
   SELECT FROM commerce.support_records r JOIN commerce.support_messages src
     ON (src.conversation_id,src.seq)=(r.conversation_id,r.source_seq)
   WHERE r.conversation_id=c.id AND src.created_at>(SELECT commerce.support_cutoff(now())::timestamptz)
     AND (sqlc.arg(reason)::text='' OR r.reason=sqlc.arg(reason))
     AND (sqlc.arg(outcome)::text='' OR r.outcome=sqlc.arg(outcome))
     AND (sqlc.arg(tag)::text='' OR sqlc.arg(tag)=ANY(r.tags))
     AND (sqlc.arg(owner)::text='' OR r.owner=sqlc.arg(owner))
     AND (sqlc.arg(status)::text='' OR r.status=sqlc.arg(status)
       OR (sqlc.arg(status)='overdue' AND r.status='open' AND r.due_at<=now()))))
ORDER BY c.last_at DESC,c.id DESC LIMIT sqlc.arg(page_size)::int;

-- name: DailyReport :many
SELECT * FROM commerce.support_daily
WHERE day>=(now() AT TIME ZONE 'UTC')::date - sqlc.arg(days)::int
 AND day>(now() AT TIME ZONE 'UTC' - interval '13 months')::date
 AND inquiries>=5 ORDER BY day;

-- name: PeriodReport :one
-- Unlike calendar-day snapshots, this includes overnight responses and
-- the present unresolved state. The source window is clipped to retention.
WITH events AS (
 SELECT conversation_id,created_at,action FROM commerce.support_messages
 WHERE created_at>(SELECT commerce.support_cutoff(now())::timestamptz)
   AND created_at>=now()-make_interval(days => sqlc.arg(days)::int)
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
SELECT count(*)::bigint AS inquiries,
 count(t.replied)::bigint AS replied, count(t.resolved)::bigint AS resolved,
 coalesce(sum(extract(epoch FROM t.replied-t.started)),0)::bigint AS first_reply_seconds,
 coalesce(sum(extract(epoch FROM t.resolved-t.started)),0)::bigint AS handling_seconds,
 count(*) FILTER (WHERE NOT c.resolved)::bigint AS currently_unresolved
FROM cohort t JOIN commerce.support_conversations c ON c.id=t.conversation_id;
