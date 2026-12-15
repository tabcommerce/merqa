ALTER TABLE public.stores ADD COLUMN samples_installed boolean NOT NULL DEFAULT false,
    ADD COLUMN sample_payment boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT sample_payment_private CHECK (NOT sample_payment OR (samples_installed AND password_enabled));

CREATE FUNCTION public.close_sample_payment() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF TG_TABLE_SCHEMA = 'commerce' THEN
        UPDATE public.stores SET sample_payment = false WHERE sample_payment;
    ELSE
        NEW.sample_payment := false;
    END IF;
    RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION public.close_sample_payment() FROM PUBLIC;
CREATE TRIGGER close_sample_on_launch BEFORE UPDATE OF password_enabled ON public.stores
    FOR EACH ROW WHEN (NOT NEW.password_enabled) EXECUTE FUNCTION public.close_sample_payment();
CREATE TRIGGER close_sample_on_selection AFTER INSERT OR UPDATE OF checkout_selection ON commerce.payment_grants
    FOR EACH ROW WHEN (NEW.checkout_selection = 'selected') EXECUTE FUNCTION public.close_sample_payment();
