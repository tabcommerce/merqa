-- A NULL conversion count and empty device identify pre-upgrade aggregates.
ALTER TABLE commerce.analytics_session_buckets
    DROP CONSTRAINT analytics_session_buckets_pkey,
    ADD COLUMN source text NOT NULL DEFAULT '' CHECK (length(source)<=255),
    ADD COLUMN landing text NOT NULL DEFAULT '' CHECK (length(landing)<=200),
    ADD COLUMN device text NOT NULL DEFAULT '' CHECK (device IN ('','mobile','desktop','tablet')),
    ADD COLUMN country text NOT NULL DEFAULT '' CHECK (country ~ '^([A-Z]{2})?$'),
    ADD COLUMN converted_sessions bigint CHECK (converted_sessions>=0),
    ADD PRIMARY KEY (bucket_start, channel, source, landing, device, country);

-- Keep only the pending checkout's sanitized context. Placement consumes it,
-- leaving just a short-lived deduplication key, independent of order deletion.
CREATE TABLE commerce.analytics_pending_sessions (
    order_id bigint PRIMARY KEY REFERENCES commerce.orders(id) ON DELETE CASCADE,
    session_hash bytea NOT NULL CHECK (octet_length(session_hash)=32),
    started_at timestamptz NOT NULL,
    channel text NOT NULL, source text NOT NULL, landing text NOT NULL,
    device text NOT NULL, country text NOT NULL
);
CREATE INDEX analytics_pending_expiry ON commerce.analytics_pending_sessions(started_at);
CREATE TABLE commerce.analytics_conversions (
    session_hash bytea PRIMARY KEY,
    started_at timestamptz NOT NULL
);
CREATE INDEX analytics_conversion_expiry ON commerce.analytics_conversions(started_at);

CREATE FUNCTION commerce.count_session_conversion() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    oid_value bigint;
    visit commerce.analytics_pending_sessions%ROWTYPE;
BEGIN
    IF TG_TABLE_NAME = 'orders' THEN
        oid_value := NEW.id;
    ELSE
        oid_value := NEW.order_id;
    END IF;
    DELETE FROM commerce.analytics_pending_sessions s USING commerce.orders o
    WHERE s.order_id = oid_value AND o.id = s.order_id
      AND o.order_state IN ('processing','on-hold','completed')
      AND o.payment_method IS DISTINCT FROM 'merqa_test'
      AND s.started_at BETWEEN now()-interval '30 days' AND now()
    RETURNING s.* INTO visit;
    IF NOT FOUND THEN RETURN NULL; END IF;

    INSERT INTO commerce.analytics_conversions VALUES (visit.session_hash, visit.started_at)
    ON CONFLICT DO NOTHING;
    IF FOUND THEN
        INSERT INTO commerce.analytics_session_buckets AS b
            (bucket_start, channel, source, landing, device, country, sessions, cart_sessions, checkout_sessions, converted_sessions)
        VALUES (date_bin(interval '15 minutes',visit.started_at,timestamptz '2000-01-01Z'),
                visit.channel,visit.source,visit.landing,visit.device,visit.country,0,0,0,1)
        ON CONFLICT (bucket_start,channel,source,landing,device,country) DO UPDATE
        SET converted_sessions = b.converted_sessions + 1;
    END IF;
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION commerce.count_session_conversion() FROM PUBLIC;
CREATE TRIGGER analytics_immediate_placement AFTER INSERT ON commerce.analytics_pending_sessions
    FOR EACH ROW EXECUTE FUNCTION commerce.count_session_conversion();
CREATE TRIGGER analytics_deferred_placement AFTER UPDATE OF order_state ON commerce.orders
    FOR EACH ROW WHEN (NEW.order_state IN ('processing','on-hold','completed') AND OLD.order_state IS DISTINCT FROM NEW.order_state)
    EXECUTE FUNCTION commerce.count_session_conversion();
