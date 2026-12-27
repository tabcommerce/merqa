-- Keep installation references out of theme archives and reusable render snapshots.
CREATE TABLE public.theme_revision_placements (
    revision_id uuid PRIMARY KEY REFERENCES public.theme_revisions(id) ON DELETE CASCADE,
    settings jsonb NOT NULL CHECK (jsonb_typeof(settings) = 'array')
);

-- Earlier revisions cannot be reconstructed from the current configuration.
INSERT INTO public.theme_revision_placements (revision_id, settings)
SELECT r.id, p.published
FROM public.themes t
JOIN public.theme_revisions r ON r.theme_id=t.id AND r.theme_version=t.version
JOIN public.external_app_placements p ON p.theme_id=t.id
WHERE p.published <> '[]'::jsonb;
