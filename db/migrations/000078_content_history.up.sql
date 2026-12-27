-- previous-release: 86c9c159ce596808336c650eb13e5f8fca99329e
-- Only explicit removal from the resource can unlink a library file.
ALTER TABLE commerce.product_media DROP CONSTRAINT product_media_media_id_fkey,
    ADD FOREIGN KEY (media_id) REFERENCES commerce.media_files(id) ON DELETE RESTRICT;
ALTER TABLE commerce.collections DROP CONSTRAINT collections_image_id_fkey,
    ADD FOREIGN KEY (image_id) REFERENCES commerce.media_files(id) ON DELETE RESTRICT;
ALTER TABLE commerce.content_entries DROP CONSTRAINT content_entries_image_id_fkey,
    ADD FOREIGN KEY (image_id) REFERENCES commerce.media_files(id) ON DELETE RESTRICT;
ALTER TABLE commerce.product_brands DROP CONSTRAINT product_brands_image_id_fkey,
    ADD FOREIGN KEY (image_id) REFERENCES commerce.media_files(id) ON DELETE RESTRICT;

-- Rebuild the private edges when restoring their source rows. Never treat
-- arbitrary text, URL fields, theme assets or order snapshots as library IDs.
CREATE TABLE commerce.store_brand_media (
    singleton boolean NOT NULL DEFAULT true REFERENCES commerce.store_settings(singleton) ON DELETE CASCADE,
    field text PRIMARY KEY CHECK(field IN ('logo','square_logo','cover_image')),
    media_id bigint NOT NULL REFERENCES commerce.media_files(id) DEFERRABLE INITIALLY DEFERRED
);
CREATE FUNCTION commerce.refresh_brand_files() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER
SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF TG_OP='UPDATE' AND NEW.checkout_settings->'brand' IS NOT DISTINCT FROM OLD.checkout_settings->'brand' THEN
        RETURN NEW;
    END IF;
    DELETE FROM commerce.store_brand_media WHERE singleton=NEW.singleton;
    INSERT INTO commerce.store_brand_media(field,media_id)
    SELECT field,(NEW.checkout_settings->'brand'->>field)::bigint
    FROM unnest(ARRAY['logo','square_logo','cover_image']) field
    WHERE nullif(NEW.checkout_settings->'brand'->>field,'') IS NOT NULL;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.refresh_brand_files() FROM PUBLIC;
INSERT INTO commerce.store_brand_media(field,media_id)
SELECT field,(s.checkout_settings->'brand'->>field)::bigint FROM commerce.store_settings s
CROSS JOIN unnest(ARRAY['logo','square_logo','cover_image']) field
WHERE nullif(s.checkout_settings->'brand'->>field,'') IS NOT NULL;
CREATE TRIGGER refresh_brand_files AFTER INSERT OR UPDATE OF checkout_settings ON commerce.store_settings
FOR EACH ROW EXECUTE FUNCTION commerce.refresh_brand_files();

CREATE TABLE commerce.metafield_media (
    document_id bigint REFERENCES commerce.native_metafield_documents(id) ON DELETE CASCADE,
    definition_id bigint REFERENCES commerce.native_field_definitions(id) ON DELETE CASCADE,
    media_id bigint REFERENCES commerce.media_files(id) DEFERRABLE INITIALLY DEFERRED,
    PRIMARY KEY (document_id,definition_id,media_id)
);
CREATE INDEX metafield_media_file ON commerce.metafield_media(media_id);
CREATE INDEX metafield_media_definition ON commerce.metafield_media(definition_id);
CREATE TABLE commerce.swatch_media (
    entry_id bigint PRIMARY KEY REFERENCES commerce.metaobject_entries(id) ON DELETE CASCADE,
    media_id bigint NOT NULL REFERENCES commerce.media_files(id) DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX swatch_media_file ON commerce.swatch_media(media_id);
CREATE FUNCTION commerce.metafield_files(doc commerce.native_metafield_documents)
RETURNS TABLE(definition_id bigint,media_id bigint) LANGUAGE sql STABLE
SET search_path=pg_catalog,pg_temp AS $$
    SELECT d.id,(x.item->>'id')::bigint
    FROM commerce.native_field_definitions d
    CROSS JOIN LATERAL jsonb_array_elements(CASE
      WHEN d.owner_type<>doc.owner_type OR d.value_type NOT IN ('file_reference','image_reference','video_reference') THEN '[]'::jsonb
      WHEN d.is_list THEN doc.values_json->d.namespace->d.key
      ELSE jsonb_build_array(doc.values_json->d.namespace->d.key) END) x(item)
    WHERE d.owner_type=doc.owner_type AND d.value_type IN ('file_reference','image_reference','video_reference')
      AND (doc.values_json->d.namespace) ? d.key
$$;
CREATE FUNCTION commerce.refresh_document_files() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER
SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF TG_TABLE_NAME='native_metafield_documents' THEN
        DELETE FROM commerce.metafield_media WHERE document_id=NEW.id;
        INSERT INTO commerce.metafield_media SELECT NEW.id,f.* FROM commerce.metafield_files(NEW) f;
    ELSE
        DELETE FROM commerce.swatch_media WHERE entry_id=NEW.id;
        INSERT INTO commerce.swatch_media
        SELECT NEW.id,nullif(NEW.values_json->>'image_id','')::bigint
        FROM commerce.metaobject_definitions d
        WHERE d.id=NEW.definition_id AND d.type='merqa_color' AND nullif(NEW.values_json->>'image_id','') IS NOT NULL;
    END IF;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.refresh_document_files() FROM PUBLIC;
REVOKE ALL ON FUNCTION commerce.metafield_files(commerce.native_metafield_documents) FROM PUBLIC;
INSERT INTO commerce.metafield_media SELECT n.id,f.* FROM commerce.native_metafield_documents n CROSS JOIN LATERAL commerce.metafield_files(n) f;
INSERT INTO commerce.swatch_media
SELECT e.id,(e.values_json->>'image_id')::bigint
FROM commerce.metaobject_entries e JOIN commerce.metaobject_definitions d ON d.id=e.definition_id
WHERE d.type='merqa_color' AND nullif(e.values_json->>'image_id','') IS NOT NULL;
CREATE TRIGGER refresh_document_files AFTER INSERT OR UPDATE OF values_json,owner_type ON commerce.native_metafield_documents
FOR EACH ROW EXECUTE FUNCTION commerce.refresh_document_files();
CREATE TRIGGER refresh_document_files AFTER INSERT OR UPDATE OF values_json,definition_id ON commerce.metaobject_entries
FOR EACH ROW EXECUTE FUNCTION commerce.refresh_document_files();

-- Single writer per immutable object key. Uploads and final deletion compete
-- for this slot before performing external I/O. A completed receipt can only
-- resume the operation associated with its own unique generation.
CREATE TABLE commerce.media_cleanup (
    storage_key text PRIMARY KEY CHECK (storage_key<>''),
    storage_revision uuid NOT NULL,
    backend text NOT NULL,
    generation uuid NOT NULL UNIQUE,
    operation text NOT NULL CHECK (operation IN ('upload','delete')),
    lease uuid NOT NULL,
    lease_until timestamptz NOT NULL,
    retry_at timestamptz NOT NULL DEFAULT now(),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts>=0)
);
CREATE INDEX media_cleanup_due ON commerce.media_cleanup(retry_at,lease_until);

-- Every answer records the definition shown to the shopper. Revision zero
-- means the original definition is unknowable, never the current fields.
ALTER TABLE commerce.forms ADD COLUMN revision bigint NOT NULL DEFAULT 1 CHECK (revision>0);
CREATE TABLE commerce.form_versions (
    form_id bigint REFERENCES commerce.forms(id) ON DELETE CASCADE,
    revision bigint CHECK (revision>=0),
    title text NOT NULL,
    fields jsonb NOT NULL CHECK (jsonb_typeof(fields)='array'),
    PRIMARY KEY(form_id,revision),
    CHECK (revision>0 OR (title='' AND fields='[]'))
);
INSERT INTO commerce.form_versions SELECT id,revision,title,fields FROM commerce.forms;
INSERT INTO commerce.form_versions SELECT DISTINCT form_id,0,'','[]'::jsonb FROM commerce.form_submissions;
ALTER TABLE commerce.form_submissions ADD COLUMN revision bigint NOT NULL DEFAULT 0;
ALTER TABLE commerce.form_submissions ALTER COLUMN revision DROP DEFAULT,
    ADD FOREIGN KEY (form_id,revision) REFERENCES commerce.form_versions(form_id,revision) ON DELETE CASCADE;
CREATE INDEX submissions_by_version ON commerce.form_submissions(form_id,revision);
CREATE FUNCTION commerce.capture_form_version() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER
SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF TG_WHEN='BEFORE' THEN
        NEW.revision:=OLD.revision+1;
    ELSE
        INSERT INTO commerce.form_versions VALUES(NEW.id,NEW.revision,NEW.title,NEW.fields);
    END IF;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.capture_form_version() FROM PUBLIC;
CREATE TRIGGER advance_form_revision BEFORE UPDATE OF title,fields,handle,status,notify_emails,success_message,revision ON commerce.forms FOR EACH ROW EXECUTE FUNCTION commerce.capture_form_version();
CREATE TRIGGER capture_form_version AFTER INSERT OR UPDATE OF title,fields,handle,status,notify_emails,success_message,revision ON commerce.forms FOR EACH ROW EXECUTE FUNCTION commerce.capture_form_version();

DROP FUNCTION commerce.submit_form(bigint,jsonb,jsonb,text,text,text);
CREATE FUNCTION commerce.form_receipt(p_form bigint,p_revision bigint,p_values jsonb,p_locale text,p_key text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE prior commerce.form_submissions%ROWTYPE;
BEGIN
    IF p_key='' THEN RETURN NULL; END IF;
    SELECT * INTO prior FROM commerce.form_submissions WHERE form_id=p_form AND client_key=p_key;
    IF NOT FOUND THEN RETURN NULL; END IF;
    IF prior.revision<>p_revision OR prior.values_json<>p_values OR prior.locale<>p_locale THEN
        RAISE EXCEPTION 'intent conflict' USING ERRCODE='23505';
    END IF;
    RETURN -prior.id;
END $$;
REVOKE ALL ON FUNCTION commerce.form_receipt(bigint,bigint,jsonb,text,text) FROM PUBLIC;
CREATE FUNCTION commerce.submit_form(p_form bigint, p_revision bigint, p_values jsonb, p_email text, p_locale text, p_key text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE receipt bigint; state text;
BEGIN
 receipt:=commerce.form_receipt(p_form,p_revision,p_values,p_locale,p_key);
 IF receipt IS NOT NULL THEN RETURN receipt; END IF;
 INSERT INTO commerce.form_submissions(form_id,revision,values_json,email_normalized,locale,client_key,mail_state)
 SELECT id,revision,p_values,NULLIF(p_email,''),p_locale,NULLIF(p_key,''),CASE WHEN cardinality(notify_emails)>0 THEN 'pending' ELSE 'skipped' END
 FROM commerce.forms WHERE id=p_form AND status='active' AND revision=p_revision
 FOR SHARE
 ON CONFLICT(form_id,client_key) DO NOTHING
 RETURNING id,mail_state INTO receipt,state;
 IF receipt IS NULL THEN RETURN commerce.form_receipt(p_form,p_revision,p_values,p_locale,p_key); END IF;
 IF state='pending' THEN
   INSERT INTO public.river_job(kind,queue,args,max_attempts)
   VALUES ('formmail','notifications',jsonb_build_object('submission_id',receipt),25);
   PERFORM pg_notify('public.river_insert','{"queue":"notifications"}');
 END IF;
 RETURN receipt;
END $$;
REVOKE ALL ON FUNCTION commerce.submit_form(bigint,bigint,jsonb,text,text,text) FROM PUBLIC;

-- Only the current manifest binds library files. Revision history, literal
-- URLs and theme assets are independent. A NULL marker means an object-backed
-- document needs verified bytes before library files can be deleted.
CREATE TABLE commerce.theme_media (
    theme_id uuid NOT NULL,
    path text NOT NULL,
    media_id bigint REFERENCES commerce.media_files(id) DEFERRABLE INITIALLY DEFERRED,
    UNIQUE NULLS NOT DISTINCT(theme_id,path,media_id),
    FOREIGN KEY (theme_id,path) REFERENCES public.theme_files(theme_id,path) ON DELETE CASCADE
);
CREATE INDEX theme_media_file ON commerce.theme_media(media_id);
CREATE FUNCTION commerce.index_theme_images(t uuid,p text,body bytea) RETURNS void
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
DECLARE doc jsonb;
BEGIN
    IF p<>'config/settings_data.json' AND p !~ '^(sections|templates)/.+[.]json$' THEN RETURN; END IF;
    IF body IS NULL THEN
        INSERT INTO commerce.theme_media VALUES(t,p,NULL);
        RETURN;
    END IF;
    BEGIN
        doc:=convert_from(body,'UTF8')::jsonb;
    EXCEPTION WHEN invalid_text_representation OR character_not_in_repertoire THEN
        -- Invalid legacy documents cannot be confidently interpreted.
        INSERT INTO commerce.theme_media VALUES(t,p,NULL);
        RETURN;
    END;
    IF p='config/settings_data.json' THEN doc:=doc->'current'; END IF;
    INSERT INTO commerce.theme_media
    SELECT DISTINCT t,p,(ref->>'id')::bigint
    FROM jsonb_path_query(doc,'strict $.** ? (@.kind == "image")') ref
    WHERE ref->>'id' ~ '^[1-9][0-9]{0,18}$';
END $$;
REVOKE ALL ON FUNCTION commerce.index_theme_images(uuid,text,bytea) FROM PUBLIC;
CREATE FUNCTION commerce.refresh_theme_images() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER
SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF NEW.path='config/settings_data.json' OR NEW.path ~ '^(sections|templates)/.+[.]json$' THEN
        DELETE FROM commerce.theme_media WHERE theme_id=NEW.theme_id AND path=NEW.path;
        PERFORM commerce.index_theme_images(NEW.theme_id,NEW.path,
            (SELECT b.body FROM public.theme_blobs b WHERE b.sha256=NEW.sha256));
    END IF;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION commerce.refresh_theme_images() FROM PUBLIC;
CREATE TRIGGER refresh_theme_images AFTER INSERT OR UPDATE OF sha256 ON public.theme_files
FOR EACH ROW EXECUTE FUNCTION commerce.refresh_theme_images();
SELECT commerce.index_theme_images(f.theme_id,f.path,b.body)
FROM public.theme_files f LEFT JOIN public.theme_blobs b ON b.sha256=f.sha256
WHERE f.path='config/settings_data.json' OR f.path ~ '^(sections|templates)/.+[.]json$';

-- A changed manifest cannot be indexed using the prior document's bytes.
CREATE FUNCTION commerce.resolve_theme_media(doc bytea) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
DECLARE item record;
BEGIN
    FOR item IN SELECT f.theme_id,f.path FROM public.theme_files f JOIN commerce.theme_media m USING(theme_id,path)
      WHERE f.sha256=sha256(doc) AND m.media_id IS NULL ORDER BY f.theme_id,f.path FOR UPDATE OF f
    LOOP
        DELETE FROM commerce.theme_media WHERE theme_id=item.theme_id AND path=item.path AND media_id IS NULL;
        IF FOUND THEN PERFORM commerce.index_theme_images(item.theme_id,item.path,doc); END IF;
    END LOOP;
END $$;
REVOKE ALL ON FUNCTION commerce.resolve_theme_media(bytea) FROM PUBLIC;
CREATE FUNCTION commerce.guard_pending_theme_images() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER
SET search_path=pg_catalog,pg_temp AS $$
BEGIN
    IF EXISTS (SELECT FROM commerce.theme_media WHERE media_id IS NULL) THEN
        RAISE EXCEPTION 'theme file references pending verification' USING ERRCODE='23001';
    END IF;
    RETURN OLD;
END $$;
REVOKE ALL ON FUNCTION commerce.guard_pending_theme_images() FROM PUBLIC;
CREATE TRIGGER guard_pending_theme_images BEFORE DELETE ON commerce.media_files
FOR EACH ROW EXECUTE FUNCTION commerce.guard_pending_theme_images();
