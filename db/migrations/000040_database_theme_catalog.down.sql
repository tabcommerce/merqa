-- Refuse rollback if any release has no stored ZIP. Restore the pre-upgrade backup instead.
ALTER TABLE public.theme_catalog_releases ALTER COLUMN package_object_id SET NOT NULL;
