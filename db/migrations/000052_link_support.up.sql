-- Independent access survives removal of an app. A linked setting leaves
-- support_enabled false so a restore without the installation fails closed.
ALTER TABLE commerce.store_settings ADD COLUMN support_installation_id uuid,
 ADD CONSTRAINT support_access_mode CHECK (NOT support_enabled OR support_installation_id IS NULL);
ALTER TABLE commerce.support_settings_receipts ADD COLUMN installation_id uuid;

CREATE FUNCTION commerce.close_linked_support() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 UPDATE commerce.store_settings SET support_installation_id=NULL, version=version+1, updated_at=now()
 WHERE support_installation_id=OLD.id;
 RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION commerce.close_linked_support() FROM PUBLIC;
CREATE TRIGGER close_linked_support AFTER UPDATE OF state,credential_state,scopes ON public.external_apps
 FOR EACH ROW WHEN (NEW.state<>'installed' OR NEW.credential_state<>'active'
 OR NOT (ARRAY['support.read','support.reply'] <@ NEW.scopes))
 EXECUTE FUNCTION commerce.close_linked_support();
CREATE TRIGGER delete_linked_support AFTER DELETE ON public.external_apps
 FOR EACH ROW EXECUTE FUNCTION commerce.close_linked_support();
