-- The primary custom domain is in the links of sent emails and generated feeds. Whoever removes
-- domains (the Admin, `store domain remove`, a hosting control plane writing the table) must make
-- another domain primary first (custom-domains.md "Primary domain").
CREATE FUNCTION public.domain_primary_guard() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
 IF OLD.is_primary AND OLD.kind = 'custom' THEN
  RAISE EXCEPTION 'primary_domain: % is the store''s primary domain; make another domain primary first', OLD.host
   USING ERRCODE = 'restrict_violation';
 END IF;
 RETURN OLD;
END $$;

CREATE TRIGGER domain_primary_guard BEFORE DELETE ON public.domains FOR EACH ROW EXECUTE FUNCTION public.domain_primary_guard();
