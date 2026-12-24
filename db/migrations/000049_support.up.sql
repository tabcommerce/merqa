ALTER TABLE commerce.store_settings ADD COLUMN support_enabled boolean NOT NULL DEFAULT false;

CREATE TABLE commerce.support_conversations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    visitor_hash bytea UNIQUE NOT NULL CHECK (octet_length(visitor_hash)=32),
    version bigint NOT NULL DEFAULT 0,
    last_seq bigint GENERATED ALWAYS AS (version) STORED,
    mode text NOT NULL DEFAULT 'bot' CHECK (mode IN ('bot','human')),
    needs_reply boolean NOT NULL DEFAULT false,
    resolved boolean NOT NULL DEFAULT false CHECK (NOT (resolved AND needs_reply)),
    last_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX support_inbox ON commerce.support_conversations(last_at DESC,id DESC);
CREATE INDEX support_pending ON commerce.support_conversations(last_at DESC,id DESC) WHERE needs_reply AND mode='bot';

-- Reserve a key before uploading. Unlinked uploads are reclaimed after an hour.
CREATE TABLE commerce.support_files (
    id uuid PRIMARY KEY,
    mime text NOT NULL,
    size_bytes integer NOT NULL CHECK (size_bytes BETWEEN 1 AND 5242880),
    expires_at timestamptz NOT NULL DEFAULT (now()+interval '1 hour'),
    retry_at timestamptz NOT NULL DEFAULT now(),
    sha256 bytea NOT NULL CHECK (octet_length(sha256)=32)
);
CREATE INDEX support_files_expiry ON commerce.support_files(greatest(expires_at,retry_at));

CREATE TABLE commerce.support_messages (
    conversation_id uuid NOT NULL REFERENCES commerce.support_conversations(id) ON DELETE CASCADE,
    seq bigint NOT NULL,
    actor_kind text NOT NULL CHECK (actor_kind IN ('guest','bot','staff')),
    actor_id uuid NOT NULL,
    action text NOT NULL CHECK (action IN ('message','reply','takeover','release','resolve','handoff')),
    body text NOT NULL CHECK (octet_length(body)<=8192),
    file_id uuid REFERENCES commerce.support_files(id) ON DELETE SET NULL,
    client_key text NOT NULL CHECK (octet_length(client_key) BETWEEN 1 AND 96),
    digest bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (conversation_id,seq),
    UNIQUE(conversation_id,actor_kind,actor_id,client_key)
);
CREATE INDEX support_message_file ON commerce.support_messages(file_id) WHERE file_id IS NOT NULL;
CREATE INDEX support_message_age ON commerce.support_messages(created_at);

-- Schedule the first expiry even in a store with no webhook receivers.
CREATE TRIGGER store_work AFTER INSERT ON commerce.support_messages
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();
CREATE TRIGGER store_work AFTER INSERT OR UPDATE OF expires_at ON commerce.support_files
 FOR EACH ROW EXECUTE FUNCTION public.hint_store_work();

CREATE TABLE commerce.support_wake (
    token_id uuid NOT NULL REFERENCES public.integration_tokens(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('dot','grok')),
    id uuid NOT NULL UNIQUE,
    target bytea NOT NULL CHECK (octet_length(target) BETWEEN 1 AND 16384),
    expires_at timestamptz NOT NULL,
    verified_at timestamptz NOT NULL DEFAULT now(),
    dirty boolean NOT NULL DEFAULT true,
    due_at timestamptz DEFAULT now(),
    event_id uuid,
    event_at timestamptz,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease uuid,
    PRIMARY KEY (token_id, kind)
);
CREATE INDEX support_wake_due ON commerce.support_wake(due_at) WHERE due_at IS NOT NULL;

CREATE FUNCTION commerce.signal_support_wake() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF NEW.needs_reply AND NEW.mode = 'bot' AND
       (TG_OP = 'INSERT' OR NOT OLD.needs_reply OR OLD.mode <> NEW.mode OR OLD.last_seq <> NEW.last_seq) THEN
        UPDATE commerce.support_wake SET dirty = true, due_at = coalesce(due_at,
          greatest(now(),event_at+CASE WHEN kind='grok' THEN interval '20 seconds' ELSE interval '1 second' END))
        WHERE NOT dirty OR due_at IS NULL;
    END IF;
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION commerce.signal_support_wake() FROM PUBLIC;
CREATE TRIGGER signal_support_wake AFTER INSERT OR UPDATE OF needs_reply, mode, version
ON commerce.support_conversations FOR EACH ROW EXECUTE FUNCTION commerce.signal_support_wake();
CREATE TRIGGER store_work AFTER INSERT OR UPDATE OF due_at ON commerce.support_wake
 FOR EACH ROW WHEN (NEW.due_at IS NOT NULL) EXECUTE FUNCTION public.hint_store_work();

ALTER TABLE public.integration_tokens DROP CONSTRAINT integration_tokens_scopes_check,
    ADD CONSTRAINT integration_tokens_scopes_check CHECK ((((cardinality(scopes) >= 1) AND (cardinality(scopes) <= 24)) AND (scopes <@ ARRAY['products.read'::text, 'products.write'::text, 'inventory.read'::text, 'inventory.write'::text, 'collections.read'::text, 'collections.write'::text, 'discounts.read'::text, 'discounts.write'::text, 'markets.read'::text, 'orders.read'::text, 'orders.write'::text, 'shipments.write'::text, 'recoveries.read'::text, 'recoveries.write'::text, 'reviews.read'::text, 'reviews.write'::text, 'reviews.settings'::text, 'forms.read'::text, 'subscriptions.read'::text, 'customers.read'::text, 'customers.write'::text, 'purchase_contracts.read'::text, 'support.read'::text, 'support.reply'::text])));

-- Subscription secrets are bound to the current grant, even across a rapid re-grant.
CREATE FUNCTION commerce.revoke_support_wake() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    DELETE FROM commerce.support_wake WHERE token_id=NEW.id;
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION commerce.revoke_support_wake() FROM PUBLIC;
CREATE TRIGGER revoke_support_wake AFTER UPDATE OF scopes,revoked_at,deleted_at,token_hash ON public.integration_tokens
FOR EACH ROW WHEN (NEW.revoked_at IS NOT NULL OR NEW.deleted_at IS NOT NULL OR NOT ('support.read'=ANY(NEW.scopes))
 OR (NEW.kind='owner' AND NEW.token_hash IS DISTINCT FROM OLD.token_hash))
EXECUTE FUNCTION commerce.revoke_support_wake();
