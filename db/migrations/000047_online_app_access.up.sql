-- Interactive grants are independent of the app's rotating background credential.
-- No ID token or bearer secret is persisted.
CREATE TABLE public.external_app_online_access (
    token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash)=32),
    assertion_id uuid NOT NULL UNIQUE,
    login_hash bytea NOT NULL REFERENCES public.sessions(token_hash) ON DELETE CASCADE,
    installation_id uuid NOT NULL REFERENCES public.external_apps(id) ON DELETE CASCADE,
    installation_revision bigint NOT NULL,
    member_role text NOT NULL,
    member_revision bigint NOT NULL,
    role_revision bigint NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX external_app_online_login ON public.external_app_online_access(login_hash);
CREATE INDEX external_app_online_app ON public.external_app_online_access(installation_id);
CREATE INDEX external_app_online_expiry ON public.external_app_online_access(expires_at);
