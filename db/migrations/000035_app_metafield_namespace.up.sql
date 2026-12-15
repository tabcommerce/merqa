-- previous-release: 000034_uninstall_notice
ALTER TABLE public.external_apps ADD CONSTRAINT app_namespace_pair UNIQUE(id,metafield_namespace);
ALTER TABLE commerce.native_field_definitions
 ADD COLUMN external_app_id uuid,
 ADD COLUMN merchant_editable boolean NOT NULL DEFAULT false,
 ADD CONSTRAINT reserved_app_namespace CHECK (starts_with(namespace,'app_') = (external_app_id IS NOT NULL)),
 ADD CONSTRAINT private_app_fields CHECK (CASE WHEN external_app_id IS NULL THEN NOT merchant_editable
   ELSE NOT public_read AND NOT filterable AND position IS NULL AND owner_type NOT IN ('page','article') END),
 ADD CONSTRAINT app_field_owner FOREIGN KEY(external_app_id,namespace)
 REFERENCES public.external_apps(id,metafield_namespace) DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX native_doc_namespaces ON commerce.native_metafield_documents USING gin(values_json);

-- Only the next due installation can be advanced. Keep a pending one-shot
-- notice linked to its token until delivery has retired its callback.
CREATE FUNCTION commerce.purge_app_fields() RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE
 a public.external_apps%ROWTYPE;
 removed bigint;
 credit bigint;
BEGIN
 SELECT * INTO a FROM public.external_apps x
 WHERE x.state='uninstalled' AND x.purge_at<=now()
 AND (x.metafield_namespace IS NOT NULL OR NOT EXISTS (
   SELECT FROM public.application_installations i WHERE i.token_id=x.token_id AND i.config IS NOT NULL))
 ORDER BY x.purge_at LIMIT 1 FOR UPDATE SKIP LOCKED;
 IF NOT FOUND THEN RETURN 0; END IF;
 PERFORM pg_advisory_xact_lock(hashtextextended('custom-data:' || (SELECT store_id FROM public.store_identity)::text,0));
 WITH batch AS MATERIALIZED (
   SELECT id,values_json FROM commerce.native_metafield_documents WHERE values_json ? a.metafield_namespace LIMIT 500 FOR UPDATE
 ), changed AS (
   UPDATE commerce.native_metafield_documents d SET values_json=d.values_json-a.metafield_namespace,
     revision=d.revision+1,updated_at=now() FROM batch b WHERE d.id=b.id
   RETURNING commerce.custom_values_bytes(b.values_json)-commerce.custom_values_bytes(d.values_json) AS delta
 ) SELECT count(*),sum(delta) INTO removed,credit FROM changed;
 IF removed>0 THEN
   UPDATE commerce.extension_usage SET used_bytes=greatest(0,used_bytes-credit);
 END IF;
 IF removed<500 THEN
   DELETE FROM commerce.native_field_definitions WHERE external_app_id=a.id;
   IF EXISTS (SELECT FROM public.application_installations WHERE token_id=a.token_id AND config IS NOT NULL) THEN
     UPDATE public.external_apps SET metafield_namespace=NULL WHERE id=a.id;
   ELSE
     DELETE FROM public.external_apps WHERE id=a.id;
     DELETE FROM public.integration_tokens WHERE id=a.token_id AND kind='app' AND revoked_at IS NOT NULL;
   END IF;
 END IF;
 RETURN CASE WHEN a.purge_at<=now()-interval '24 hours' THEN -1 ELSE 1 END;
END $$;
REVOKE ALL ON FUNCTION commerce.purge_app_fields() FROM PUBLIC;
