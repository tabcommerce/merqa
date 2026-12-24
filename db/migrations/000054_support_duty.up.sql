-- The pause switch controls automation only. Keep it independent of visitor access.
CREATE TABLE commerce.support_duty (
    singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
    paused boolean NOT NULL DEFAULT false,
    version bigint NOT NULL DEFAULT 0
);
INSERT INTO commerce.support_duty DEFAULT VALUES;
CREATE TABLE commerce.support_duty_receipts (
    actor_id uuid NOT NULL,
    client_key text NOT NULL CHECK (octet_length(client_key) BETWEEN 1 AND 96),
    paused boolean NOT NULL,
    version bigint NOT NULL,
    PRIMARY KEY(actor_id,client_key)
);

-- The first unanswered message starts a single waiting period. Further inbound
-- messages and transfers must not postpone escalation or produce more alerts.
CREATE TABLE commerce.support_waiting (
    conversation_id uuid PRIMARY KEY REFERENCES commerce.support_conversations ON DELETE CASCADE,
    since timestamptz NOT NULL,
    alerted_at timestamptz
);
CREATE INDEX support_waiting_due ON commerce.support_waiting(since) WHERE alerted_at IS NULL;
CREATE INDEX support_waiting_order ON commerce.support_waiting(since,conversation_id);
INSERT INTO commerce.support_waiting(conversation_id,since)
SELECT id,last_at FROM commerce.support_conversations WHERE needs_reply;
CREATE FUNCTION commerce.track_support_wait() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF NEW.needs_reply THEN
        INSERT INTO commerce.support_waiting(conversation_id,since) VALUES(NEW.id,NEW.last_at)
        ON CONFLICT DO NOTHING;
    ELSIF TG_OP='UPDATE' AND OLD.needs_reply THEN
        DELETE FROM commerce.support_waiting WHERE conversation_id=NEW.id;
    END IF;
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION commerce.track_support_wait() FROM PUBLIC;
CREATE TRIGGER track_support_wait AFTER INSERT OR UPDATE OF needs_reply
 ON commerce.support_conversations FOR EACH ROW EXECUTE FUNCTION commerce.track_support_wait();

-- A verified webhook starts monitoring but cannot attest to an inbox sync.
CREATE TABLE commerce.support_duty_tokens (
    token_id uuid PRIMARY KEY REFERENCES public.integration_tokens ON DELETE CASCADE,
    started_at timestamptz NOT NULL DEFAULT now(),
    last_sync_at timestamptz,
    offline_at timestamptz,
    warned_expiry timestamptz,
    expired_at timestamptz
);
INSERT INTO commerce.support_duty_tokens(token_id) SELECT DISTINCT token_id FROM commerce.support_wake;
CREATE FUNCTION commerce.track_support_receiver() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    INSERT INTO commerce.support_duty_tokens(token_id) VALUES(NEW.token_id) ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION commerce.track_support_receiver() FROM PUBLIC;
CREATE TRIGGER track_support_receiver AFTER INSERT ON commerce.support_wake
 FOR EACH ROW EXECUTE FUNCTION commerce.track_support_receiver();
CREATE TRIGGER store_work AFTER INSERT OR UPDATE OF last_sync_at ON commerce.support_duty_tokens
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER UPDATE OF paused ON commerce.support_duty
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
