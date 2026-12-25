-- Also covers linked access removed by an app lifecycle trigger.
CREATE FUNCTION commerce.notify_support_availability() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,pg_temp AS $$
BEGIN
 PERFORM pg_notify('merqa_support','availability');
 RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION commerce.notify_support_availability() FROM PUBLIC;
CREATE TRIGGER notify_support_availability
 AFTER INSERT OR DELETE OR UPDATE OF support_enabled,support_installation_id ON commerce.store_settings
 FOR EACH ROW EXECUTE FUNCTION commerce.notify_support_availability();
