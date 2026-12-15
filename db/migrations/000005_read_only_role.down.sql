UPDATE public.team_roles SET permissions = array_remove(array_remove(permissions, 'files.write'), 'markets.read'),
    revision = nextval('public.team_role_revision'), updated_at = now()
WHERE permissions && ARRAY['files.write','markets.read'];
