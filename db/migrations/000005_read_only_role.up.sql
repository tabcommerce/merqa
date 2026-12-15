-- Preserve file access for existing custom writers. The walkthrough's named
-- read-only preset also needs market choices when reviewing commerce data.
UPDATE public.team_roles r
SET permissions = array_append(r.permissions, 'files.write'),
    revision = nextval('public.team_role_revision'), updated_at = now()
WHERE NOT ('files.write' = ANY(r.permissions))
  AND EXISTS (SELECT FROM unnest(r.permissions) p WHERE p NOT LIKE '%.read');

UPDATE public.team_roles r
SET permissions = array_append(r.permissions, 'markets.read'),
    revision = nextval('public.team_role_revision'), updated_at = now()
WHERE lower(r.name) = 'read only'
  AND NOT ('markets.read' = ANY(r.permissions))
  AND NOT EXISTS (SELECT FROM unnest(r.permissions) p WHERE p NOT LIKE '%.read');
