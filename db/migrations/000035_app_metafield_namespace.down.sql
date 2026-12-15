DO $$ BEGIN
 IF EXISTS (SELECT FROM commerce.native_field_definitions WHERE external_app_id IS NOT NULL) THEN
   RAISE EXCEPTION 'Remove application fields before downgrading';
 END IF;
END $$;
DROP FUNCTION commerce.purge_app_fields();
DROP INDEX commerce.native_doc_namespaces;
ALTER TABLE commerce.native_field_definitions DROP COLUMN external_app_id, DROP COLUMN merchant_editable;
ALTER TABLE public.external_apps DROP CONSTRAINT app_namespace_pair;
