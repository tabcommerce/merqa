-- previous-release: docs/plan/2026-12-11-xa-a2-schema.md
-- Deferred in both directions so installation, rotation and purge are atomic.
-- Owner credentials have no app key and cannot satisfy an installation FK.
ALTER TABLE public.integration_tokens
    ADD COLUMN kind text NOT NULL DEFAULT 'owner',
    ALTER COLUMN user_id DROP NOT NULL,
    ADD CONSTRAINT integration_kind_owner CHECK (
        (kind='owner' AND user_id IS NOT NULL) OR
        (kind='app' AND user_id IS NULL AND deleted_at IS NULL)),
    ADD COLUMN app_token_id uuid GENERATED ALWAYS AS (CASE WHEN kind='app' THEN id END) STORED,
    ADD COLUMN access_revoked boolean GENERATED ALWAYS AS (revoked_at IS NOT NULL) STORED,
    ADD UNIQUE (app_token_id, access_revoked),
    ADD FOREIGN KEY (app_token_id) REFERENCES public.external_apps(token_id) DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE public.external_apps
    ADD COLUMN requires_revocation boolean GENERATED ALWAYS AS
        (state='uninstalled' OR credential_state='reauthorization_required') STORED,
    ADD FOREIGN KEY (token_id, requires_revocation)
        REFERENCES public.integration_tokens(app_token_id, access_revoked) DEFERRABLE INITIALLY DEFERRED;
