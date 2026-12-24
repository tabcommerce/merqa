DO $$
BEGIN
    IF EXISTS (SELECT FROM public.external_app_placements) OR EXISTS (SELECT FROM public.external_app_releases) THEN
        RAISE EXCEPTION 'Cannot downgrade with configured app extensions';
    END IF;
END $$;
DROP VIEW public.active_app_extensions;
DROP TABLE public.external_app_placements, public.external_app_releases, commerce.support_settings_receipts;
