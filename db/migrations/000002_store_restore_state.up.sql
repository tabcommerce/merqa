CREATE TABLE public.store_restore_state (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    job text NOT NULL CHECK (job <> ''),
    manifest_sha256 text NOT NULL CHECK (manifest_sha256 ~ '^[0-9a-f]{64}$'),
    identity_mode text NOT NULL CHECK (identity_mode IN ('keep', 'new')),
    restored_at timestamptz NOT NULL DEFAULT now(),
    quarantined boolean NOT NULL DEFAULT true,
    opened_at timestamptz,
    report jsonb NOT NULL,
    CHECK (quarantined = (opened_at IS NULL))
);

CREATE FUNCTION public.store_is_open() RETURNS boolean
LANGUAGE sql STABLE SET search_path = pg_catalog AS $$
    SELECT EXISTS (SELECT FROM public.store_identity)
       AND NOT EXISTS (SELECT FROM public.store_restore_state WHERE quarantined)
$$;
