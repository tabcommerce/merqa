-- Retention has a monotone lower bound. Re-extending the window cannot
-- reveal records awaiting physical deletion by the bounded cleanup worker.
CREATE TABLE commerce.support_capacity (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    version bigint NOT NULL DEFAULT 0 CHECK (version >= 0),
    retention_days integer NOT NULL DEFAULT 90 CHECK (retention_days IN (30,90,180,365)),
    retained_after timestamptz NOT NULL DEFAULT '-infinity',
    daily_upload_bytes bigint NOT NULL DEFAULT 536870912 CHECK (daily_upload_bytes BETWEEN 5242880 AND 1099511627776)
);
INSERT INTO commerce.support_capacity DEFAULT VALUES;
CREATE TRIGGER store_work AFTER UPDATE OF retention_days ON commerce.support_capacity
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();

CREATE TABLE commerce.support_capacity_receipts (
    actor_id uuid NOT NULL,
    client_key text NOT NULL CHECK (octet_length(client_key) BETWEEN 1 AND 96),
    version bigint NOT NULL,
    retention_days integer NOT NULL,
    daily_upload_bytes bigint NOT NULL,
    confirm_expiry boolean NOT NULL,
    PRIMARY KEY (actor_id,client_key)
);

CREATE TABLE commerce.support_usage (
    day date PRIMARY KEY,
    uploaded_bytes bigint NOT NULL DEFAULT 0 CHECK (uploaded_bytes >= 0),
    sampled_at timestamptz,
    text_bytes bigint NOT NULL DEFAULT 0,
    attachment_bytes bigint NOT NULL DEFAULT 0
);

CREATE FUNCTION commerce.support_cutoff(at_time timestamptz) RETURNS timestamptz
LANGUAGE sql STABLE STRICT SET search_path=pg_catalog,pg_temp AS $$
    SELECT greatest(retained_after,at_time-retention_days*interval '24 hours')
    FROM commerce.support_capacity WHERE singleton
$$;
REVOKE ALL ON FUNCTION commerce.support_cutoff(timestamptz) FROM PUBLIC;

-- A literal two-character Han search has no internal trigrams. Index
-- only adjacent Han pairs, never copies of all tokens or user queries.
CREATE FUNCTION commerce.support_bigrams(value text) RETURNS text[]
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path=pg_catalog,pg_temp AS $$
    SELECT array_agg(pair)
    FROM (
        SELECT ch || lead(ch) OVER (ORDER BY n) AS pair
        FROM string_to_table(value,NULL) WITH ORDINALITY AS units(ch,n)
    ) AS pairs
    WHERE pair COLLATE "C" ~ '[㐀-䶿一-鿿]{2}'
$$;
REVOKE ALL ON FUNCTION commerce.support_bigrams(text) FROM PUBLIC;
CREATE INDEX support_han ON commerce.support_messages
USING gin (commerce.support_bigrams(body)) WHERE body COLLATE "C" ~ '[㐀-䶿一-鿿]{2}';
