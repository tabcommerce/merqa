-- previous-release: docs/plan/2026-12-11-xa-a2-schema.md
-- Retained rows keep both unique keys until the purge deletes the installation.
CREATE TABLE public.external_apps (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id text COLLATE "C" UNIQUE NOT NULL CHECK (octet_length(client_id) BETWEEN 1 AND 2048),
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    metadata bytea NOT NULL CHECK (octet_length(metadata) BETWEEN 1 AND 32768),
    manifest_digest bytea NOT NULL CHECK (octet_length(manifest_digest) = 32),
    metafield_namespace text COLLATE "C" UNIQUE CHECK (metafield_namespace ~ '^app_[a-z][a-z0-9_]{1,31}$'),
    scopes text[] NOT NULL CHECK (cardinality(scopes) BETWEEN 1 AND 24),
    token_id uuid UNIQUE NOT NULL,
    state text NOT NULL DEFAULT 'installed' CHECK (state IN ('installed','uninstalled')),
    credential_state text NOT NULL DEFAULT 'active' CHECK (credential_state IN ('active','reauthorization_required')),
    family_hash bytea UNIQUE CHECK (octet_length(family_hash) = 32),
    refresh_hash bytea CHECK (octet_length(refresh_hash) = 32),
    previous_refresh_hash bytea CHECK (octet_length(previous_refresh_hash) = 32),
    confirmed boolean NOT NULL DEFAULT false,
    rotated_at timestamptz,
    installer_id uuid REFERENCES public.memberships(user_id) ON DELETE SET NULL,
    verified boolean NOT NULL DEFAULT false,
    installed_at timestamptz NOT NULL DEFAULT now(),
    uninstalled_at timestamptz,
    purge_at timestamptz,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    CHECK ((state = 'installed' AND uninstalled_at IS NULL AND purge_at IS NULL)
        OR (state = 'uninstalled' AND uninstalled_at IS NOT NULL AND purge_at IS NOT NULL AND purge_at >= uninstalled_at)),
    CHECK (CASE WHEN state = 'installed' AND credential_state = 'active'
        THEN family_hash IS NOT NULL AND refresh_hash IS NOT NULL
        ELSE family_hash IS NULL AND refresh_hash IS NULL AND previous_refresh_hash IS NULL END)
);
CREATE INDEX external_apps_due ON public.external_apps(purge_at) WHERE state='uninstalled';

CREATE TABLE public.external_app_codes (
    code_hash bytea PRIMARY KEY CHECK (octet_length(code_hash) = 32),
    client_id text COLLATE "C" NOT NULL CHECK (octet_length(client_id) BETWEEN 1 AND 2048),
    redirect_uri text NOT NULL,
    code_challenge text NOT NULL CHECK (code_challenge ~ '^[A-Za-z0-9_-]{43}$'),
    scopes text[] NOT NULL CHECK (cardinality(scopes) BETWEEN 1 AND 24),
    consented_by uuid NOT NULL REFERENCES public.memberships(user_id) ON DELETE CASCADE,
    metadata bytea NOT NULL CHECK (octet_length(metadata) BETWEEN 1 AND 32768),
    manifest_digest bytea NOT NULL CHECK (octet_length(manifest_digest) = 32),
    verified boolean NOT NULL DEFAULT false,
    expires_at timestamptz NOT NULL,
    redeemed_at timestamptz,
    installation_id uuid REFERENCES public.external_apps(id) ON DELETE CASCADE,
    CHECK ((redeemed_at IS NULL) = (installation_id IS NULL))
);
