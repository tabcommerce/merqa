-- name: Inbox :many
SELECT c.* FROM commerce.support_conversations c
WHERE (c.last_at,c.id)<(sqlc.arg(before_at)::timestamptz,sqlc.arg(before_id)::uuid)
AND c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz)
ORDER BY c.last_at DESC,c.id DESC LIMIT sqlc.arg(page_size);

-- name: Pending :many
-- Keep the partial index usable even after PostgreSQL switches to generic plans.
SELECT c.* FROM commerce.support_conversations c
WHERE (c.last_at,c.id)<(sqlc.arg(before_at)::timestamptz,sqlc.arg(before_id)::uuid)
AND c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz) AND c.needs_reply AND c.mode='bot'
AND NOT EXISTS (SELECT FROM commerce.support_duty AS duty WHERE duty.paused)
ORDER BY c.last_at DESC,c.id DESC LIMIT sqlc.arg(page_size);

-- name: Search :many
SELECT c.* FROM commerce.support_conversations c
WHERE (c.last_at,c.id)<(sqlc.arg(before_at)::timestamptz,sqlc.arg(before_id)::uuid)
AND c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz)
AND EXISTS (SELECT FROM commerce.support_messages m WHERE m.conversation_id=c.id
 AND m.created_at>(SELECT commerce.support_cutoff(now())::timestamptz) AND m.body<>'' AND lower(m.body) LIKE lower(sqlc.arg(pattern)::text) ESCAPE '!')
ORDER BY c.last_at DESC,c.id DESC LIMIT sqlc.arg(page_size);

-- name: SearchHan :many
-- Materialize hits before paging. Otherwise the generic plan can evaluate
-- the bigram function once per retained message on the sixth execution.
WITH matches AS MATERIALIZED (
 SELECT DISTINCT m.conversation_id FROM commerce.support_messages m
 WHERE m.created_at>(SELECT commerce.support_cutoff(now())::timestamptz)
 AND m.body COLLATE "C" ~ '[㐀-䶿一-鿿]{2}'
 AND commerce.support_bigrams(m.body) @> ARRAY[sqlc.arg(pair)::text]
)
SELECT c.* FROM commerce.support_conversations c
WHERE (c.last_at,c.id)<(sqlc.arg(before_at)::timestamptz,sqlc.arg(before_id)::uuid)
AND c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz)
AND c.id IN (SELECT conversation_id FROM matches)
ORDER BY c.last_at DESC,c.id DESC LIMIT sqlc.arg(page_size);

-- name: Activity :many
SELECT c.* FROM commerce.support_conversations c
WHERE (c.last_at,c.id)>(sqlc.arg(since_at)::timestamptz,sqlc.arg(since_id)::uuid)
AND c.last_at>(SELECT commerce.support_cutoff(now())::timestamptz)
ORDER BY c.last_at,c.id LIMIT sqlc.arg(page_size);

-- name: Metrics :one
SELECT count(DISTINCT conversation_id)::bigint AS conversations,
 count(*) FILTER (WHERE actor_kind='guest') AS inbound,
 count(*) FILTER (WHERE actor_kind='staff' AND action='reply') AS staff_replies,
 count(*) FILTER (WHERE actor_kind='bot' AND action='reply') AS bot_replies,
 count(*) FILTER (WHERE action='handoff') AS handoffs,
 count(*) FILTER (WHERE action='resolve') AS resolutions,
 count(f.id) AS attachments,
 coalesce(sum(octet_length(m.body)),0)::bigint AS text_bytes,
 coalesce(sum(f.size_bytes),0)::bigint AS attachment_bytes
FROM commerce.support_messages m
LEFT JOIN commerce.support_files f ON f.id=m.file_id AND f.expires_at>now()
WHERE created_at>=sqlc.arg(start_at)::timestamptz
 AND created_at>(SELECT commerce.support_cutoff(now())::timestamptz) AND created_at<sqlc.arg(end_at)::timestamptz;
