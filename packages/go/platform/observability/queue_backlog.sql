WITH consumer_groups AS (
    SELECT unnest($1::text[]) AS name
    UNION SELECT consumer_group FROM watermill_offsets_platform_events
), ready AS (
    SELECT queue, count(*) AS n, min(scheduled_at) AS oldest
    FROM river_job WHERE state IN ('available','retryable','scheduled') AND scheduled_at <= now()
    GROUP BY queue
), queues AS (
    SELECT unnest($2::text[]) AS queue UNION SELECT name FROM river_queue UNION SELECT queue FROM ready
)
SELECT 'event.' || g.name, 0::bigint, greatest(0,floor(extract(epoch FROM now()-m.created_at::timestamptz)))::bigint
FROM consumer_groups g
LEFT JOIN watermill_offsets_platform_events o ON o.consumer_group=g.name
LEFT JOIN LATERAL (
    SELECT created_at FROM watermill_platform_events
    WHERE (transaction_id,"offset") > (coalesce(o.last_processed_transaction_id,'0'::xid8),coalesce(o.offset_acked,0))
    ORDER BY transaction_id,"offset" LIMIT 1
) m ON true
UNION ALL
SELECT 'river.' || q.queue, coalesce(r.n,0), greatest(0,floor(extract(epoch FROM now()-r.oldest)))::bigint
FROM queues q LEFT JOIN ready r USING(queue)
ORDER BY 1
