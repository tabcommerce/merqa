-- Merqa Host sign-in (packages/contracts/host-sso.md).
--
-- host_sso_keys holds the Ed25519 public key the Host control plane gave this
-- store with `store init --host-sso-public-key`. No row means the instance
-- trusts no control plane and POST /auth/host answers 404: every self-hosted
-- store. The key belongs to the deployment, not to the store's data, so a
-- store export leaves it behind.
CREATE TABLE public.host_sso_keys (
    singleton boolean DEFAULT true NOT NULL,
    public_key bytea NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT host_sso_keys_pkey PRIMARY KEY (singleton),
    CONSTRAINT host_sso_keys_singleton_check CHECK (singleton),
    CONSTRAINT host_sso_keys_public_key_check CHECK ((octet_length(public_key) = 32))
);

-- host_sso_tickets remembers each ticket id that was presented, so a ticket
-- signs in once. A row is useless after expires_at (the ticket's own expiry
-- plus the clock allowance); Jobs' data retention run deletes it.
CREATE TABLE public.host_sso_tickets (
    jti text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT host_sso_tickets_pkey PRIMARY KEY (jti),
    CONSTRAINT host_sso_tickets_jti_check CHECK ((jti ~ '^[A-Za-z0-9_-]{22,64}$'::text))
);

CREATE INDEX host_sso_tickets_expires_idx ON public.host_sso_tickets USING btree (expires_at);
