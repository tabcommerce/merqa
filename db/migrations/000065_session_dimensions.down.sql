DROP TRIGGER analytics_deferred_placement ON commerce.orders;
DROP TABLE commerce.analytics_pending_sessions, commerce.analytics_conversions;
DROP FUNCTION commerce.count_session_conversion();
LOCK TABLE commerce.analytics_session_buckets IN ACCESS EXCLUSIVE MODE;
CREATE TEMP TABLE old_traffic ON COMMIT DROP AS
SELECT bucket_start,channel,sum(sessions)::bigint AS sessions,sum(cart_sessions)::bigint AS cart_sessions,
       sum(checkout_sessions)::bigint AS checkout_sessions
FROM commerce.analytics_session_buckets GROUP BY bucket_start,channel;
TRUNCATE commerce.analytics_session_buckets;
ALTER TABLE commerce.analytics_session_buckets DROP CONSTRAINT analytics_session_buckets_pkey,
    DROP COLUMN source, DROP COLUMN landing, DROP COLUMN device, DROP COLUMN country, DROP COLUMN converted_sessions,
    ADD PRIMARY KEY (bucket_start,channel);
INSERT INTO commerce.analytics_session_buckets SELECT * FROM old_traffic;
