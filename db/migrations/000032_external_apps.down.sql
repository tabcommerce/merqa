-- previous-release: docs/plan/2026-12-11-xa-a2-schema.md
DO $$
BEGIN
    IF EXISTS (SELECT FROM public.external_apps) THEN
        RAISE EXCEPTION 'cannot downgrade while external apps exist';
    END IF;
END $$;
DROP TABLE public.external_app_codes, public.external_apps;
