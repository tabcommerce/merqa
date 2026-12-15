-- previous-release: docs/plan/2026-12-11-xa-a2-schema.md
DO $$
BEGIN
    IF EXISTS (SELECT FROM public.integration_tokens WHERE kind='app') OR EXISTS (SELECT FROM public.external_apps) THEN
        RAISE EXCEPTION 'cannot downgrade while external apps exist';
    END IF;
END $$;
ALTER TABLE public.external_apps DROP COLUMN requires_revocation;
ALTER TABLE public.integration_tokens DROP COLUMN app_token_id, DROP COLUMN access_revoked,
    DROP COLUMN kind, ALTER COLUMN user_id SET NOT NULL;
