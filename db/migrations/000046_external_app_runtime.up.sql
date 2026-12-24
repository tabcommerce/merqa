CREATE TABLE commerce.support_settings_receipts (
    actor_id uuid NOT NULL,
    client_key text NOT NULL CHECK (octet_length(client_key) BETWEEN 1 AND 96),
    expected_version bigint NOT NULL,
    enabled boolean NOT NULL,
    version bigint NOT NULL,
    PRIMARY KEY (actor_id, client_key)
);

CREATE TABLE public.external_app_placements (
    slot text PRIMARY KEY,
    theme_id uuid UNIQUE REFERENCES public.themes(id) ON DELETE CASCADE,
    revision bigint NOT NULL CHECK (revision>0),
    draft jsonb NOT NULL,
    published jsonb NOT NULL,
    previous jsonb,
    request_key text NOT NULL,
    request_digest bytea NOT NULL,
    CHECK (slot=coalesce(theme_id::text,'checkout'))
);

-- Only signed template text is cached. Assets stay on the publisher's CDN.
CREATE TABLE public.external_app_releases (
    app_id uuid PRIMARY KEY REFERENCES public.external_apps(id) ON DELETE CASCADE,
    manifest_digest bytea NOT NULL CHECK (octet_length(manifest_digest)=32),
    active jsonb NOT NULL,
    previous jsonb,
    high_water bigint NOT NULL CHECK (high_water>0),
    paused boolean NOT NULL DEFAULT false,
    generation bigint NOT NULL DEFAULT 1 CHECK (generation>0)
);

-- Expiry of a rotating OAuth access token does not uninstall the extension.
CREATE VIEW public.active_app_extensions WITH (security_barrier=true) AS
SELECT a.id,a.client_id,a.metadata,a.revision,r.active AS release
FROM public.external_apps a
JOIN public.external_app_releases r ON r.app_id=a.id AND r.manifest_digest=a.manifest_digest
JOIN public.integration_tokens t ON t.id=a.token_id
WHERE a.state='installed' AND a.credential_state='active' AND t.revoked_at IS NULL
AND EXISTS (SELECT FROM public.memberships WHERE role='owner' AND suspended_at IS NULL)
AND NOT EXISTS (SELECT FROM public.store_exit);

CREATE TRIGGER placements_first_publish AFTER INSERT ON public.external_app_placements
    FOR EACH ROW WHEN (NEW.published <> '[]'::jsonb) EXECUTE FUNCTION public.edge_pause_changed();
CREATE TRIGGER placements_publish AFTER UPDATE OF published ON public.external_app_placements
    FOR EACH ROW WHEN (OLD.published IS DISTINCT FROM NEW.published) EXECUTE FUNCTION public.edge_pause_changed();
CREATE TRIGGER extensions_available AFTER INSERT OR UPDATE OF active ON public.external_app_releases
    FOR EACH ROW EXECUTE FUNCTION public.edge_pause_changed();
