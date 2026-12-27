DO $$
BEGIN
    IF EXISTS (SELECT FROM commerce.media_cleanup) THEN
        RAISE EXCEPTION 'drain media operations before rollback';
    END IF;
END $$;
DROP FUNCTION commerce.submit_form(bigint,bigint,jsonb,text,text,text);
DROP FUNCTION commerce.form_receipt(bigint,bigint,jsonb,text,text);
DROP TRIGGER advance_form_revision ON commerce.forms;
DROP TRIGGER capture_form_version ON commerce.forms;
DROP FUNCTION commerce.capture_form_version();
ALTER TABLE commerce.form_submissions DROP COLUMN revision;
DROP TABLE commerce.form_versions;
ALTER TABLE commerce.forms DROP COLUMN revision;
DROP TABLE commerce.media_cleanup;
DROP TRIGGER refresh_brand_files ON commerce.store_settings;
DROP FUNCTION commerce.refresh_brand_files();
DROP TABLE commerce.store_brand_media;
DROP TRIGGER refresh_document_files ON commerce.native_metafield_documents;
DROP TRIGGER refresh_document_files ON commerce.metaobject_entries;
DROP FUNCTION commerce.refresh_document_files();
DROP FUNCTION commerce.metafield_files(commerce.native_metafield_documents);
DROP TABLE commerce.metafield_media,commerce.swatch_media;
ALTER TABLE commerce.product_media DROP CONSTRAINT product_media_media_id_fkey,
    ADD FOREIGN KEY (media_id) REFERENCES commerce.media_files(id) ON DELETE CASCADE;
ALTER TABLE commerce.collections DROP CONSTRAINT collections_image_id_fkey,
    ADD FOREIGN KEY (image_id) REFERENCES commerce.media_files(id) ON DELETE SET NULL;
ALTER TABLE commerce.content_entries DROP CONSTRAINT content_entries_image_id_fkey,
    ADD FOREIGN KEY (image_id) REFERENCES commerce.media_files(id) ON DELETE SET NULL;
ALTER TABLE commerce.product_brands DROP CONSTRAINT product_brands_image_id_fkey,
    ADD FOREIGN KEY (image_id) REFERENCES commerce.media_files(id) ON DELETE SET NULL;
CREATE FUNCTION commerce.submit_form(p_form bigint, p_fields jsonb, p_values jsonb, p_email text, p_locale text, p_key text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE receipt bigint; state text;
BEGIN
 INSERT INTO commerce.form_submissions(form_id,values_json,email_normalized,locale,client_key,mail_state)
 SELECT id,p_values,NULLIF(p_email,''),p_locale,NULLIF(p_key,''),CASE WHEN cardinality(notify_emails)>0 THEN 'pending' ELSE 'skipped' END
 FROM commerce.forms WHERE id=p_form AND status='active' AND fields=p_fields
 FOR SHARE
 ON CONFLICT(form_id,client_key) DO NOTHING
 RETURNING id,mail_state INTO receipt,state;
 IF receipt IS NULL AND p_key<>'' THEN
   SELECT -s.id INTO receipt FROM commerce.form_submissions s JOIN commerce.forms f ON f.id=s.form_id
   WHERE s.form_id=p_form AND s.client_key=p_key AND s.values_json=p_values AND f.status='active';
   IF receipt IS NULL AND EXISTS (SELECT FROM commerce.form_submissions WHERE form_id=p_form AND client_key=p_key) THEN
     RAISE EXCEPTION 'intent conflict' USING ERRCODE='23505';
   END IF;
 END IF;
 IF state='pending' THEN
   INSERT INTO public.river_job(kind,queue,args,max_attempts)
   VALUES ('formmail','notifications',jsonb_build_object('submission_id',receipt),25);
   PERFORM pg_notify('public.river_insert','{"queue":"notifications"}');
 END IF;
 RETURN receipt;
END $$;
REVOKE ALL ON FUNCTION commerce.submit_form(bigint,jsonb,jsonb,text,text,text) FROM PUBLIC;
DROP TRIGGER guard_pending_theme_images ON commerce.media_files;
DROP FUNCTION commerce.guard_pending_theme_images();
DROP FUNCTION commerce.resolve_theme_media(bytea);
DROP TRIGGER refresh_theme_images ON public.theme_files;
DROP FUNCTION commerce.refresh_theme_images();
DROP FUNCTION commerce.index_theme_images(uuid,text,bytea);
DROP TABLE commerce.theme_media;
