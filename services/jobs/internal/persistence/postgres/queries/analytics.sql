-- name: MoveAnalyticsSessionBatch :exec
-- Only the v2 sink consumes these claimed rows. A retry after commit acknowledges none.
WITH moved AS (
    DELETE FROM session_buffer s WHERE s.batch_id = $1 AND s.deliver_to_pg
    RETURNING s.bucket_start, s.channel, s.source, s.landing, s.device, s.country, s.sessions, s.cart_sessions, s.checkout_sessions
), applied AS (
    INSERT INTO commerce.analytics_session_buckets AS b
        (bucket_start, channel, source, landing, device, country, sessions, cart_sessions, checkout_sessions, converted_sessions)
    SELECT bucket_start, channel, source, landing, device, country, sum(sessions)::bigint, sum(cart_sessions)::bigint, sum(checkout_sessions)::bigint, 0
    FROM moved GROUP BY bucket_start, channel, source, landing, device, country ORDER BY bucket_start, channel, source, landing, device, country
    ON CONFLICT (bucket_start, channel, source, landing, device, country) DO UPDATE
    SET sessions = b.sessions + EXCLUDED.sessions,
        cart_sessions = b.cart_sessions + EXCLUDED.cart_sessions,
        checkout_sessions = b.checkout_sessions + EXCLUDED.checkout_sessions
    RETURNING b.bucket_start
)
INSERT INTO store_job_status AS s(job,last_run_at,activity_at)
SELECT 'session_delivery',now(),max(a.bucket_start)+interval '15 minutes'
FROM applied a HAVING count(*)>0
ON CONFLICT(job) DO UPDATE SET activity_at=greatest(s.activity_at,EXCLUDED.activity_at);
